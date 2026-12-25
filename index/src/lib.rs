//! Exact top-k search by dot product over float32 vectors, standard library
//! only and no unsafe code.
//!
//! The result is the same as a plain scan that sums each dot product in
//! float64, in index order (the Go reference in the memory service): score
//! order, ties on the lower row, and bit-identical scores. Speed comes from
//! a first pass in float32 that only picks candidates. The candidates are
//! then scored again in float64, and the answer is accepted only when the
//! float32 rounding bound proves that no row outside the candidates could
//! belong in it. Otherwise the plain float64 scan runs.

use std::cmp::Ordering;
use std::fmt;

/// Largest accepted vector size.
pub const MAX_DIM: usize = 8192;
/// Largest accepted magnitude of one value. Vectors are meant to be
/// L2-normalised; the bound keeps every score far inside float32 range
/// (8192 * 1e3 * 1e3 = 8.2e9).
pub const MAX_ABS: f32 = 1.0e3;

/// Longest socket path the server accepts, in bytes. macOS allows 104 bytes
/// for a Unix socket address and Linux 108, including the final zero byte.
pub const MAX_SOCKET_PATH: usize = 100;

/// Says whether a socket path is usable: not empty and within
/// [`MAX_SOCKET_PATH`] bytes.
#[must_use]
pub fn socket_path_ok(path: &str) -> bool {
    !path.is_empty() && path.len() <= MAX_SOCKET_PATH
}

/// Says whether a folder with this owner and mode may hold the socket: it
/// must belong to `owner` and be closed to group and others (no bit of
/// 0o077 set). The folder is the real guard: whoever can write to it can
/// swap the socket or the lock file, and some systems do not check a
/// socket file's own mode on connect.
#[must_use]
#[expect(
    clippy::verbose_bit_mask,
    reason = "the mask is the usual way to write file mode bits"
)]
pub fn socket_folder_ok(folder_uid: u32, folder_mode: u32, owner: u32) -> bool {
    folder_uid == owner && folder_mode & 0o077 == 0
}

/// A counting gate: at most `max` holders at once, the rest wait.
#[derive(Debug)]
pub struct Gate {
    free: std::sync::Mutex<usize>,
    freed: std::sync::Condvar,
}

/// Holds one place in a [`Gate`]; dropping it gives the place back, also
/// when the holder's thread unwinds.
#[derive(Debug)]
pub struct Pass<'a>(&'a Gate);

impl Gate {
    /// A gate with `max` places; a `max` of 0 counts as 1.
    #[must_use]
    pub fn new(max: usize) -> Self {
        Self {
            free: std::sync::Mutex::new(max.max(1)),
            freed: std::sync::Condvar::new(),
        }
    }

    /// Waits for a free place and takes it. A poisoned lock is still a
    /// valid count (it is only ever changed by one step), so it is used.
    pub fn enter(&self) -> Pass<'_> {
        let mut free = self
            .free
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        while *free == 0 {
            free = self
                .freed
                .wait(free)
                .unwrap_or_else(std::sync::PoisonError::into_inner);
        }
        *free -= 1;
        Pass(self)
    }
}

impl Drop for Pass<'_> {
    fn drop(&mut self) {
        let mut free = self
            .0
            .free
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        *free += 1;
        self.0.freed.notify_one();
    }
}

/// Why a vector file or a query was refused.
#[derive(Debug, PartialEq, Eq)]
pub enum Error {
    /// The data is not a whole number of rows of the stated size, or a
    /// query has the wrong length.
    Shape,
    /// A value is not finite or is larger than [`MAX_ABS`].
    Value,
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Shape => write!(f, "vector data has the wrong shape"),
            Error::Value => write!(f, "vector holds a value that is not finite or is too large"),
        }
    }
}

impl std::error::Error for Error {}

fn check(values: &[f32]) -> Result<(), Error> {
    if values.iter().all(|v| v.is_finite() && v.abs() <= MAX_ABS) {
        Ok(())
    } else {
        Err(Error::Value)
    }
}

/// An immutable set of vectors of one size, stored flat.
pub struct Index {
    dim: usize,
    data: Vec<f32>,
    /// Largest Euclidean norm of any row, rounded up.
    max_norm: f64,
}

/// One result: the row and its dot product with the query.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Hit {
    /// Row number in the index, from 0.
    pub doc: u32,
    /// Dot product with the query, summed in float64 in index order.
    pub score: f64,
}

/// Best first: higher score, then lower row.
fn better(a: &Hit, b: &Hit) -> Ordering {
    b.score.total_cmp(&a.score).then(a.doc.cmp(&b.doc))
}

/// The reference dot product: float64 sum in index order.
#[inline]
fn dot64(a: &[f32], b: &[f32]) -> f64 {
    let mut sum = 0.0f64;
    for (x, y) in a.iter().zip(b) {
        sum += f64::from(*x) * f64::from(*y);
    }
    sum
}

/// The fast dot product: float32 sum in eight lanes. Used only to pick
/// candidates; see `Index::slack` for its error bound.
#[inline]
fn dot32(a: &[f32], b: &[f32]) -> f32 {
    let mut acc = [0.0f32; 8];
    let (ca, ra) = a.as_chunks::<8>();
    let (cb, rb) = b.as_chunks::<8>();
    for (x, y) in ca.iter().zip(cb) {
        for i in 0..8 {
            acc[i] += x[i] * y[i];
        }
    }
    let mut sum: f32 = acc.iter().sum();
    for (x, y) in ra.iter().zip(rb) {
        sum += x * y;
    }
    sum
}

fn norm(v: &[f32]) -> f64 {
    dot64(v, v).sqrt()
}

/// Keeps the best `m` hits seen, sorted best first.
fn keep(top: &mut Vec<Hit>, m: usize, hit: Hit) {
    if top.len() == m && better(&hit, &top[m - 1]) != Ordering::Less {
        return; // most rows stop here
    }
    let at = top.partition_point(|h| better(h, &hit) == Ordering::Less);
    top.insert(at, hit);
    top.truncate(m);
}

impl Index {
    /// Builds an index from little-endian float32 bytes.
    ///
    /// # Errors
    ///
    /// [`Error::Shape`] when `dim` is 0 or over [`MAX_DIM`], or the bytes are
    /// not a whole number of rows; [`Error::Value`] when a value is not
    /// finite or is over [`MAX_ABS`].
    pub fn from_le_bytes(bytes: &[u8], dim: usize) -> Result<Index, Error> {
        if dim == 0 || dim > MAX_DIM || !bytes.len().is_multiple_of(dim * 4) {
            return Err(Error::Shape);
        }
        let data: Vec<f32> = bytes
            .as_chunks::<4>()
            .0
            .iter()
            .map(|b| f32::from_le_bytes(*b))
            .collect();
        check(&data)?;
        if data.len() / dim > u32::MAX as usize {
            return Err(Error::Shape);
        }
        let max_norm = data.chunks_exact(dim).map(norm).fold(0.0, f64::max);
        Ok(Index {
            dim,
            data,
            max_norm,
        })
    }

    /// The size of every vector.
    #[must_use]
    pub fn dim(&self) -> usize {
        self.dim
    }

    /// The number of rows.
    #[must_use]
    pub fn len(&self) -> usize {
        self.data.len() / self.dim
    }

    /// True when the index holds no rows.
    #[must_use]
    pub fn is_empty(&self) -> bool {
        self.data.is_empty()
    }

    /// An upper bound on `|dot32(q, row) - dot64(q, row)|` for every row.
    ///
    /// Write `S = sum(|q_i * row_i|)` and T for the true dot product.
    ///
    /// float32 side. Each product is fl(x*y) = x*y*(1+d) + e with |d| <= u,
    /// u = 2^-24, and |e| <= 2^-150 (the underflow term; half the smallest
    /// subnormal). Each float32 addition is fl(a+b) = (a+b)*(1+d), |d| <= u,
    /// with no underflow term, because a sum that lands in the subnormal
    /// range is exact. Nothing overflows: |x|,|y| <= 1e3 and n <= 8192 keep
    /// every partial sum below 8.2e9. `dot32` adds the n products in a fixed
    /// tree (eight lanes, then the lanes, then the tail); every product
    /// passes through at most n-1 additions, so for any such order
    /// `|dot32 - T|` <= gamma(n) * S + n * 2^-150 * (1 + gamma(n)), with
    /// gamma(n) = n*u / (1 - n*u) (Higham, Accuracy and Stability of
    /// Numerical Algorithms, 2nd ed., section 3.1: the bound holds for
    /// every order of summation). n <= 8192 keeps n*u below 0.0005.
    ///
    /// float64 side. A product of two float32 values is exact in float64
    /// (48 significant bits), so `|dot64 - T|` <= gamma64(n-1) * S, below
    /// 1e-12 * S.
    ///
    /// S <= |q| * |row| <= `|q| * max_norm` (Cauchy-Schwarz). The norms here
    /// are computed in float64 with a relative error below 1e-12.
    ///
    /// So the difference is at most (gamma(n) + 1e-12) * (1 + 1e-11) * |q| *
    /// `max_norm` + n * 2^-149. The code returns twice gamma(n) times the
    /// computed norms plus n * 1e-37; gamma(n) >= 5.9e-8 makes the doubling
    /// far larger than every float64 term above, and 1e-37 > 2^-149. The
    /// same margin covers the rounding of `floor + slack` in `search`:
    /// `|floor| <= |q| * max_norm * (1 + gamma(n))`, so that rounding is below
    /// `1.2e-16 * |q| * max_norm`.
    fn slack(&self, q: &[f32]) -> f64 {
        // dim <= MAX_DIM, so the conversion is exact.
        let n = f64::from(u32::try_from(self.dim).unwrap_or(u32::MAX));
        let u = f64::from(f32::EPSILON) / 2.0;
        let gamma = n * u / (1.0 - n * u);
        2.0 * gamma * norm(q) * self.max_norm + n * 1.0e-37
    }

    fn scan<F: Fn(&[f32]) -> f64>(&self, m: usize, first: usize, rows: &[f32], f: F) -> Vec<Hit> {
        let mut top: Vec<Hit> = Vec::with_capacity(m + 1);
        for (i, row) in rows.chunks_exact(self.dim).enumerate() {
            let hit = Hit {
                // from_le_bytes refuses more than u32::MAX rows.
                doc: u32::try_from(first + i).unwrap_or(u32::MAX),
                score: f(row),
            };
            keep(&mut top, m, hit);
        }
        top
    }

    /// The best m rows under scoring function f, best first, on `threads`
    /// threads.
    fn top<F: Fn(&[f32]) -> f64 + Sync>(&self, m: usize, threads: usize, f: F) -> Vec<Hit> {
        let n = self.len();
        let threads = threads.clamp(1, 64).min(n.div_ceil(4096).max(1));
        let per = n.div_ceil(threads);
        let mut all: Vec<Hit> = Vec::with_capacity(m * threads);
        let f = &f;
        std::thread::scope(|s| {
            let handles: Vec<_> = self
                .data
                .chunks(per * self.dim)
                .enumerate()
                .map(|(t, rows)| s.spawn(move || self.scan(m, t * per, rows, f)))
                .collect();
            for h in handles {
                match h.join() {
                    Ok(part) => all.extend(part),
                    // A scan cannot panic on checked input. If one ever did,
                    // a partial answer must not be returned.
                    Err(e) => std::panic::resume_unwind(e),
                }
            }
        });
        all.sort_by(better);
        all.truncate(m);
        all
    }

    fn checked<'a>(&self, q: &'a [f32], k: usize) -> Result<(&'a [f32], usize), Error> {
        if q.len() != self.dim {
            return Err(Error::Shape);
        }
        check(q)?;
        Ok((q, k.min(self.len())))
    }

    /// The reference answer: every row scored in float64.
    ///
    /// # Errors
    ///
    /// [`Error::Shape`] when the query has the wrong length; [`Error::Value`]
    /// when it holds a value that is not finite or is over [`MAX_ABS`].
    pub fn search_plain(&self, q: &[f32], k: usize, threads: usize) -> Result<Vec<Hit>, Error> {
        let (q, k) = self.checked(q, k)?;
        if k == 0 {
            return Ok(Vec::new());
        }
        Ok(self.top(k, threads, |row| dot64(q, row)))
    }

    /// Returns the k rows with the largest dot product, best first: the
    /// same rows and scores as `search_plain`. The second value is true
    /// when the fast path was proven and used.
    ///
    /// # Errors
    ///
    /// As [`Index::search_plain`].
    pub fn search(&self, q: &[f32], k: usize, threads: usize) -> Result<(Vec<Hit>, bool), Error> {
        let (q, k) = self.checked(q, k)?;
        if k == 0 {
            return Ok((Vec::new(), true));
        }
        let n = self.len();
        let m = (2 * k).max(k + 64).min(n);
        let cands = self.top(m, threads, |row| f64::from(dot32(q, row)));
        // Every row outside the candidates has a float32 score no higher
        // than the last candidate's.
        let floor = cands[m - 1].score;
        let mut exact: Vec<Hit> = cands
            .iter()
            .map(|c| {
                let at = c.doc as usize * self.dim;
                Hit {
                    doc: c.doc,
                    score: dot64(q, &self.data[at..at + self.dim]),
                }
            })
            .collect();
        exact.sort_by(better);
        exact.truncate(k);
        // Proven when all rows are candidates. Otherwise: a row r outside
        // the candidates has dot32(r) <= floor (it lost to the last
        // candidate in the float32 order), so dot64(r) <= floor + slack.
        // If the k-th exact score among the candidates is strictly above
        // that, r is strictly below k rows and cannot be in the answer, not
        // even on a tie. The k best candidates by exact score are then the k
        // best rows overall, in the reference order.
        if m == n || exact[k - 1].score > floor + self.slack(q) {
            return Ok((exact, true));
        }
        Ok((self.top(k, threads, |row| dot64(q, row)), false))
    }
}

#[cfg(test)]
#[allow(clippy::cast_precision_loss, clippy::cast_possible_truncation)]
mod tests {
    use super::*;

    // Small deterministic generator; no dependency needed.
    struct Lcg(u64);
    impl Lcg {
        fn next(&mut self) -> u32 {
            self.0 = self
                .0
                .wrapping_mul(6_364_136_223_846_793_005)
                .wrapping_add(1_442_695_040_888_963_407);
            (self.0 >> 33) as u32
        }
        fn unit(&mut self) -> f32 {
            (self.next() % 20001) as f32 / 10000.0 - 1.0
        }
    }

    fn bytes(v: &[f32]) -> Vec<u8> {
        v.iter().flat_map(|x| x.to_le_bytes()).collect()
    }

    fn full_sort(data: &[f32], dim: usize, q: &[f32]) -> Vec<Hit> {
        let mut all: Vec<Hit> = data
            .chunks_exact(dim)
            .enumerate()
            .map(|(d, row)| Hit {
                doc: d as u32,
                score: dot64(q, row),
            })
            .collect();
        all.sort_by(better);
        all
    }

    #[test]
    fn shape_and_values() {
        assert!(Index::from_le_bytes(&bytes(&[1.0, 0.0, 0.0]), 2).is_err());
        assert!(Index::from_le_bytes(&bytes(&[1.0]), 0).is_err());
        for bad in [f32::NAN, f32::INFINITY, 2.0e3] {
            assert_eq!(
                Index::from_le_bytes(&bytes(&[bad, 0.0]), 2).err(),
                Some(Error::Value)
            );
        }
        let ix = Index::from_le_bytes(&bytes(&[1.0, 0.0, 0.0, 1.0]), 2).unwrap();
        assert_eq!(ix.len(), 2);
        assert!(ix.search(&[1.0], 1, 1).is_err());
        assert!(ix.search(&[f32::NAN, 0.0], 1, 1).is_err());
        assert_eq!(ix.search(&[1.0, 0.0], 0, 1).unwrap().0, Vec::new());
        let empty = Index::from_le_bytes(&[], 2).unwrap();
        assert!(empty.is_empty() && empty.search(&[1.0, 0.0], 5, 4).unwrap().0.is_empty());
    }

    // Small integer values give thousands of exact ties. With few distinct
    // scores (dim 4) the proof must fail and the plain scan take over; with
    // more (dim 24) either path may run. The answer must equal a full sort
    // for every k and thread count in both.
    #[test]
    fn ties_fall_back_and_match_full_sort() {
        assert!(ties(4) > 0, "the fallback path was never exercised");
        ties(24);
    }

    fn ties(dim: usize) -> usize {
        let mut rng = Lcg(7);
        let n = 20_000usize;
        let data: Vec<f32> = (0..n * dim)
            .map(|_| (rng.next() % 5) as f32 - 2.0)
            .collect();
        let ix = Index::from_le_bytes(&bytes(&data), dim).unwrap();
        let mut fell_back = 0;
        for trial in 0..40 {
            let q: Vec<f32> = (0..dim).map(|_| (rng.next() % 5) as f32 - 2.0).collect();
            let all = full_sort(&data, dim, &q);
            let k = 1 + (rng.next() as usize % 300);
            for threads in [1usize, 3, 8] {
                let (got, fast) = ix.search(&q, k, threads).unwrap();
                fell_back += usize::from(!fast);
                assert_eq!(&got[..], &all[..k], "trial {trial} k {k} threads {threads}");
                assert_eq!(ix.search_plain(&q, k, threads).unwrap(), got);
            }
        }
        fell_back
    }

    // Unit-length rows, the real case: the fast path must be the one used,
    // and rows and scores must equal the full float64 sort bit for bit.
    #[test]
    fn unit_vectors_use_the_fast_path_and_match() {
        let mut rng = Lcg(11);
        let (n, dim) = (30_000usize, 96usize);
        let mut data: Vec<f32> = (0..n * dim).map(|_| rng.unit()).collect();
        for row in data.chunks_exact_mut(dim) {
            let len = norm(row) as f32;
            for v in row.iter_mut() {
                *v /= len;
            }
        }
        let ix = Index::from_le_bytes(&bytes(&data), dim).unwrap();
        let mut fast_used = 0;
        for trial in 0..60 {
            let q: Vec<f32> = (0..dim).map(|_| rng.unit()).collect();
            let all = full_sort(&data, dim, &q);
            let k = 1 + (rng.next() as usize % 250);
            let (got, fast) = ix.search(&q, k, 1 + trial % 5).unwrap();
            fast_used += usize::from(fast);
            assert_eq!(&got[..], &all[..k], "trial {trial} k {k}");
        }
        assert!(
            fast_used >= 55,
            "fast path used only {fast_used} of 60 times"
        );
    }

    // The stated bound must hold on adversarial-looking data: mixed
    // magnitudes and signs that cancel.
    #[test]
    fn rounding_bound_holds() {
        let mut rng = Lcg(3);
        for dim in [1usize, 7, 8, 9, 64, 768, 8192] {
            let mut data = Vec::new();
            for r in 0..40 {
                for i in 0..dim {
                    let scale = [1.0e-3f32, 1.0, 1.0e3][(r + i) % 3];
                    data.push(rng.unit() * scale);
                }
            }
            let ix = Index::from_le_bytes(&bytes(&data), dim).unwrap();
            for _ in 0..10 {
                let q: Vec<f32> = (0..dim)
                    .map(|i| rng.unit() * [1.0e3f32, 1.0e-2][i % 2])
                    .collect();
                let slack = ix.slack(&q);
                for row in data.chunks_exact(dim) {
                    let diff = (f64::from(dot32(&q, row)) - dot64(&q, row)).abs();
                    assert!(diff <= slack, "dim {dim}: {diff} > {slack}");
                }
            }
        }
    }

    #[test]
    fn largest_allowed_values_stay_finite() {
        let dim = MAX_DIM;
        let data = vec![MAX_ABS; dim * 2];
        let ix = Index::from_le_bytes(&bytes(&data), dim).unwrap();
        let (got, _) = ix.search(&vec![MAX_ABS; dim], 2, 2).unwrap();
        assert!(got.iter().all(|h| h.score.is_finite()) && got[0].doc == 0 && got[1].doc == 1);
    }

    #[test]
    fn socket_folder_rule() {
        assert!(socket_folder_ok(501, 0o700, 501));
        assert!(socket_folder_ok(501, 0o40700, 501));
        assert!(!socket_folder_ok(501, 0o750, 501));
        assert!(!socket_folder_ok(501, 0o701, 501));
        assert!(!socket_folder_ok(0, 0o700, 501));
    }

    #[test]
    fn gate_limits_and_gives_back() {
        let gate = std::sync::Arc::new(Gate::new(2));
        let inside = std::sync::Arc::new(std::sync::atomic::AtomicUsize::new(0));
        let most = std::sync::Arc::new(std::sync::atomic::AtomicUsize::new(0));
        let mut hs = Vec::new();
        for i in 0..8 {
            let (gate, inside, most) = (gate.clone(), inside.clone(), most.clone());
            hs.push(std::thread::spawn(move || {
                let _pass = gate.enter();
                let now = inside.fetch_add(1, std::sync::atomic::Ordering::SeqCst) + 1;
                most.fetch_max(now, std::sync::atomic::Ordering::SeqCst);
                std::thread::sleep(std::time::Duration::from_millis(10));
                inside.fetch_sub(1, std::sync::atomic::Ordering::SeqCst);
                assert!(i != 3, "one holder fails while inside");
            }));
        }
        let failed = hs
            .into_iter()
            .map(std::thread::JoinHandle::join)
            .filter(Result::is_err)
            .count();
        assert_eq!(failed, 1);
        assert!(most.load(std::sync::atomic::Ordering::SeqCst) <= 2);
        // Both places are free again, the failed holder's included.
        let (_a, _b) = (gate.enter(), gate.enter());
    }

    #[test]
    fn socket_path_limit() {
        assert!(!socket_path_ok(""));
        assert!(socket_path_ok("ix.sock"));
        assert!(socket_path_ok(&"x".repeat(MAX_SOCKET_PATH)));
        assert!(!socket_path_ok(&"x".repeat(MAX_SOCKET_PATH + 1)));
    }
}
