//! memory-index: loads one float32 vector file and answers exact top-k
//! queries on a Unix socket. It holds no knowledge text and decides nothing
//! about audiences; the Go service owns the items and can rebuild this
//! process's data at any time.
//!
//! Wire format, little-endian, one request per frame, any number of frames
//! per connection:
//!   request:  u32 k, u32 dim, dim * f32
//!   response: u32 status (0 ok, 1 bad request), u32 n, n * (u32 row, f64 score)
//!
//! Usage: memory-index --vectors FILE --dim N --socket PATH [--threads N]
//!        memory-index --vectors FILE --dim N --bench K [--threads N]

use memory_index::{Gate, Index};
use std::io::{self, BufWriter, Read, Write};
use std::os::unix::fs::{FileTypeExt, MetadataExt, OpenOptionsExt, PermissionsExt};
use std::os::unix::net::{UnixListener, UnixStream};
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

const MAX_K: u32 = 10_000;
/// The largest vector file that is read: 8 GiB.
const MAX_VECTOR_BYTES: u64 = 8 << 30;
const MAX_CONNS: usize = 64;
/// Scans run at once. Each scan already uses every thread it was given,
/// so more at once only adds threads that wait for a processor.
const MAX_SCANS: usize = 2;
// An idle connection is closed after this long, so idle callers cannot
// hold all the places for long. The Go client dials again when its kept
// connection has gone.
const IDLE: Duration = Duration::from_secs(15);
const FRAME: Duration = Duration::from_secs(5);

fn fail(msg: &str) -> ! {
    let _ = writeln!(io::stderr(), "memory-index: {msg}");
    std::process::exit(2);
}

/// Fills buf from the stream, giving up at the deadline. The limit is on
/// the whole read, not on each piece, so a sender cannot hold a frame open
/// by trickling bytes.
fn read_by(mut stream: &UnixStream, buf: &mut [u8], deadline: Instant) -> io::Result<()> {
    let mut got = 0;
    while got < buf.len() {
        let left = deadline.saturating_duration_since(Instant::now());
        if left.is_zero() {
            return Err(io::ErrorKind::TimedOut.into());
        }
        stream.set_read_timeout(Some(left))?;
        match stream.read(&mut buf[got..]) {
            Ok(0) => return Err(io::ErrorKind::UnexpectedEof.into()),
            Ok(n) => got += n,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(e) => return Err(e),
        }
    }
    Ok(())
}

fn refuse(w: &mut impl Write) -> io::Result<()> {
    w.write_all(&1u32.to_le_bytes())?;
    w.write_all(&0u32.to_le_bytes())?;
    w.flush()
}

/// Gives a connection's place back when its thread ends, however it ends.
struct Slot(Arc<AtomicUsize>);

impl Drop for Slot {
    fn drop(&mut self) {
        self.0.fetch_sub(1, Ordering::SeqCst);
    }
}

fn serve(stream: &UnixStream, ix: &Index, threads: usize, scans: &Gate) -> io::Result<()> {
    stream.set_write_timeout(Some(FRAME))?;
    let mut w = BufWriter::new(stream);
    let mut head = [0u8; 8];
    let mut raw = vec![0u8; ix.dim() * 4];
    let mut q = vec![0f32; ix.dim()];
    loop {
        // Waiting for the next request may take up to IDLE; once its first
        // byte is due, the whole frame has FRAME to arrive.
        if read_by(stream, &mut head[..1], Instant::now() + IDLE).is_err() {
            return Ok(()); // closed or idle
        }
        let deadline = Instant::now() + FRAME;
        read_by(stream, &mut head[1..], deadline)?;
        let k = u32::from_le_bytes([head[0], head[1], head[2], head[3]]);
        let dim = u32::from_le_bytes([head[4], head[5], head[6], head[7]]);
        if dim as usize != ix.dim() || k > MAX_K {
            // The frame length is unknown from here on, so answer and hang up.
            return refuse(&mut w);
        }
        read_by(stream, &mut raw, deadline)?;
        for (v, b) in q.iter_mut().zip(raw.as_chunks::<4>().0) {
            *v = f32::from_le_bytes(*b);
        }
        let found = {
            let _pass = scans.enter();
            ix.search(&q, k as usize, threads)
        };
        match found {
            Ok((hits, _)) => {
                w.write_all(&0u32.to_le_bytes())?;
                // At most MAX_K hits, so the count fits.
                let count = u32::try_from(hits.len()).unwrap_or(u32::MAX);
                w.write_all(&count.to_le_bytes())?;
                for h in hits {
                    w.write_all(&h.doc.to_le_bytes())?;
                    w.write_all(&h.score.to_le_bytes())?;
                }
                w.flush()?;
            }
            Err(_) => refuse(&mut w)?, // frame was read whole; the connection stays usable
        }
    }
}

/// Takes the socket path for this process and listens on it. One server
/// per path: an exclusive lock on PATH.lock, held for the life of the
/// process, decides who may touch the socket. Ends the process with a
/// message when the path cannot be taken safely.
fn take_socket(path: &str) -> (std::fs::File, UnixListener) {
    // One server per socket path: an exclusive lock on PATH.lock, held for
    // the life of the process, decides who may touch the socket. Only the
    // holder removes a stale socket, so two starters cannot unlink each
    // other's. The lock file is never removed.
    let lock_path = format!("{path}.lock");
    // Nothing is ever created through a link. A name that is there must
    // be a plain file and is opened as it is; a name that is not there is
    // created with create_new, which refuses a link, a dangling one too.
    let mut open = std::fs::OpenOptions::new();
    open.write(true).mode(0o600);
    match std::fs::symlink_metadata(&lock_path) {
        Ok(m) if m.file_type().is_file() => {}
        Ok(_) => fail("the lock file is a link or not a plain file; refusing to serve"),
        Err(e) if e.kind() == io::ErrorKind::NotFound => {
            open.create_new(true);
        }
        Err(e) => fail(&format!("lock file: {e}")),
    }
    let lock = open
        .open(&lock_path)
        .unwrap_or_else(|e| fail(&format!("open lock file: {e}")));
    // The same rule as the Go listener: the folder is the real guard. It
    // must belong to this process's user and be closed to group and others
    // (mode 0700), so nobody else can reach, swap or remove the socket or
    // the lock file, at any moment, the one between bind and chmod below
    // included. The user is taken from the lock file this process has just
    // opened for writing; the name must be that very file and not a link.
    let held = lock
        .metadata()
        .unwrap_or_else(|e| fail(&format!("lock file: {e}")));
    let named =
        std::fs::symlink_metadata(&lock_path).unwrap_or_else(|e| fail(&format!("lock file: {e}")));
    if !named.file_type().is_file() || named.dev() != held.dev() || named.ino() != held.ino() {
        fail("the lock file is a link or was swapped; refusing to serve");
    }
    let folder = std::path::Path::new(&path)
        .parent()
        .filter(|p| !p.as_os_str().is_empty())
        .unwrap_or_else(|| std::path::Path::new("."));
    let fmeta = std::fs::metadata(folder).unwrap_or_else(|e| fail(&format!("socket folder: {e}")));
    if !fmeta.is_dir() || !memory_index::socket_folder_ok(fmeta.uid(), fmeta.mode(), held.uid()) {
        fail(
            "the socket's folder must belong to this user and be closed to group and others (mode 0700)",
        );
    }
    if lock.try_lock().is_err() {
        fail("another process is already serving on --socket");
    }
    if let Ok(meta) = std::fs::symlink_metadata(path) {
        if !meta.file_type().is_socket() {
            fail("--socket path exists and is not a socket");
        }
        std::fs::remove_file(path).unwrap_or_else(|e| fail(&format!("remove stale socket: {e}")));
    }
    let listener = UnixListener::bind(path).unwrap_or_else(|e| fail(&format!("bind: {e}")));
    if let Err(e) = std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o600)) {
        fail(&format!("chmod socket: {e}"));
    }
    (lock, listener)
}

fn main() {
    let mut vectors = None;
    let mut socket = None;
    let mut dim = 0usize;
    let mut bench = 0usize;
    let mut threads = std::thread::available_parallelism().map_or(1, std::num::NonZero::get);
    let mut args = std::env::args().skip(1);
    while let Some(a) = args.next() {
        let mut val = || args.next().unwrap_or_else(|| fail("flag needs a value"));
        match a.as_str() {
            "--vectors" => vectors = Some(val()),
            "--socket" => socket = Some(val()),
            "--dim" => dim = val().parse().unwrap_or_else(|_| fail("bad --dim")),
            "--bench" => bench = val().parse().unwrap_or_else(|_| fail("bad --bench")),
            "--threads" => threads = val().parse().unwrap_or_else(|_| fail("bad --threads")),
            _ => fail("unknown flag"),
        }
    }
    let vectors = vectors.unwrap_or_else(|| fail("--vectors is required"));
    // The size is looked at before the file is read into memory, so a wrong
    // path to something huge is refused instead of filling the machine.
    let vmeta = std::fs::metadata(&vectors).unwrap_or_else(|e| fail(&format!("vectors: {e}")));
    if !vmeta.is_file() || vmeta.len() > MAX_VECTOR_BYTES {
        fail(&format!(
            "vectors: not a regular file of at most {MAX_VECTOR_BYTES} bytes"
        ));
    }
    let bytes = std::fs::read(&vectors).unwrap_or_else(|e| fail(&format!("read vectors: {e}")));
    let ix = Index::from_le_bytes(&bytes, dim).unwrap_or_else(|e| fail(&e.to_string()));
    drop(bytes);

    if bench > 0 {
        let q: Vec<f32> = (0..dim)
            .map(|i| (f32::from(u8::try_from(i * 37 % 101).unwrap_or(0)) - 50.0) / 400.0)
            .collect();
        let mut fast_used = 0;
        let mut times: Vec<f64> = (0..15)
            .map(|_| {
                let t = Instant::now();
                let (hits, fast) = ix
                    .search(&q, bench, threads)
                    .unwrap_or_else(|e| fail(&e.to_string()));
                fast_used += usize::from(fast);
                std::hint::black_box(hits);
                t.elapsed().as_secs_f64() * 1000.0
            })
            .collect();
        times.sort_by(f64::total_cmp);
        println!(
            "rows {} dim {} k {} threads {} median_ms {:.2} max_ms {:.2} fast_path {}/15",
            ix.len(),
            dim,
            bench,
            threads,
            times[7],
            times[14],
            fast_used
        );
        return;
    }

    let path = socket.unwrap_or_else(|| fail("--socket or --bench is required"));
    // macOS allows 104 bytes for a Unix socket address and Linux 108.
    if !memory_index::socket_path_ok(&path) {
        fail("--socket path is empty or over 100 bytes; use a shorter path");
    }
    let (lock, listener) = take_socket(&path);
    let _ = writeln!(
        io::stderr(),
        "memory-index: {} rows, dim {}, {} threads, socket {}",
        ix.len(),
        ix.dim(),
        threads,
        path
    );
    let ix = Arc::new(ix);
    let open = Arc::new(AtomicUsize::new(0));
    let scans = Arc::new(Gate::new(MAX_SCANS));
    for conn in listener.incoming() {
        let Ok(stream) = conn else { continue };
        if open.fetch_add(1, Ordering::SeqCst) >= MAX_CONNS {
            open.fetch_sub(1, Ordering::SeqCst);
            continue; // dropped: too many connections
        }
        let slot = Slot(Arc::clone(&open));
        let (ix, scans) = (Arc::clone(&ix), Arc::clone(&scans));
        std::thread::spawn(move || {
            let _slot = slot; // given back when this thread ends, also if a scan fails
            let _ = serve(&stream, &ix, threads, &scans);
        });
    }
    drop(lock);
}
