// Package gitread reads the files of a local git repository at one commit
// and turns them into items for the memory layer. It never writes to the
// repository, never checks anything out, never talks to a remote and
// never lets the repository's own configuration reach the git program: it
// asks git, working in an empty repository of its own, for the tree and
// the file contents of a commit stored in the repository's objects. The commit id is the generation, so
// "what did the record say at this commit" has one exact answer.
package gitread

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Conuco-Tech/conucos-coa/brainnote"
	"github.com/Conuco-Tech/conucos-coa/record"
)

// Options says what to take from the commit.
type Options struct {
	// Exts lists the file endings to take, lower case with the dot
	// (".md"). Empty means DefaultExts.
	Exts []string
	// Prefixes limits the read to these folders or files inside the
	// repository ("docs", "modules/memory"). Empty means everything.
	Prefixes []string
	// MaxFile is the largest file taken, in bytes. 0 means DefaultMaxFile.
	MaxFile int64
	// ChunkBytes splits a longer file into pieces of at most this many
	// bytes. 0 means DefaultChunk.
	ChunkBytes int
	// Class is the source class given to every item. Empty means unknown,
	// the strictest. With Notes it is the most open class a note may
	// declare for itself: a note that declares a more open one gets Class.
	Class record.SourceClass
	// Notes says the repository is a shelf of this project's own notes:
	// a Markdown file whose front matter parses as a note keeps the id,
	// kind, status, class, dates and links it declares. Leave it off for
	// any repository whose content is not trusted to declare a rule.
	Notes bool
	// Name is put in each item's source ("name@commit:path"). Empty means
	// the last part of the repository path.
	Name string
	// HardLinks accepts object files that have a second name elsewhere.
	// A plain local "git clone" shares its packs with the repository it
	// was cloned from in this way. Leave it off for a repository someone
	// else prepared: such a file may belong to another repository.
	HardLinks bool
}

// Defaults.
const (
	DefaultMaxFile = 256 << 10
	DefaultChunk   = 2000
	// MaxFiles is the most files one read takes; a larger tree is an error
	// and nothing is returned, so a partial record is never served.
	MaxFiles = 200000
	// MaxTotal is the most bytes of selected files one read takes, by
	// the sizes the tree states. A larger selection is an error.
	MaxTotal = 2 << 30
)

// DefaultExts is taken when Options.Exts is empty: text people write.
var DefaultExts = []string{".md", ".markdown", ".txt", ".rst", ".adoc",
	".go", ".rs", ".py", ".js", ".ts", ".tsx", ".jsx", ".java", ".kt", ".swift", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".rb", ".php",
	".sh", ".sql", ".lean", ".tla", ".cedar", ".toml", ".yaml", ".yml", ".proto", ".tf"}

// Result is one read.
type Result struct {
	Commit    string // full commit id: the generation
	CommitDay int64  // commit time in whole days since 1970-01-01 UTC
	Items     []record.Item
	Files     int            // files taken
	Skipped   map[string]int // reason -> files left out
	// Tightened counts notes that declare a more open source class than
	// the read allows and were taken under the read's stricter class.
	Tightened int
}

// ErrRev marks a revision that is not taken.
var ErrRev = errors.New("revision not valid")

// session is one read of a repository. The git program is never pointed
// at the repository itself: a repository's own configuration file can
// name programs for git to run (a signature checker, a pager, a filter, a
// file-system monitor, an alias) and a list of settings to switch off is
// only as good as the list. Instead git works in an empty repository of
// this program's own, made in a temporary folder, and is given the
// untrusted repository's object store as a second place to find objects.
// So the only configuration git reads is ours, and the only thing taken
// from the repository is stored objects. Branch and tag names are read by
// this program from the repository's plain files.
type session struct {
	own     string // our empty git folder
	gitdir  string // the repository's git folder (never passed to git)
	objects string // its object store
}

// ErrRepo marks a repository that is not taken.
var ErrRepo = errors.New("repository not usable")

func isDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// open finds the repository's git folder and makes our own. The caller
// must call close.
func open(repo string, hardLinks bool) (*session, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRepo, err)
	}
	gitdir := abs
	if fi, err := os.Lstat(filepath.Join(abs, ".git")); err == nil {
		// A ".git" that is a file points at a git folder somewhere else
		// (a linked work tree or a submodule), and a link could point
		// anywhere. Neither is followed.
		if !fi.IsDir() {
			return nil, fmt.Errorf("%w: .git is not a folder (a linked work tree, a submodule or a link); give the main repository", ErrRepo)
		}
		gitdir = filepath.Join(abs, ".git")
	}
	objects := filepath.Join(gitdir, "objects")
	if !isDir(objects) || !isDir(filepath.Join(gitdir, "refs")) {
		return nil, fmt.Errorf("%w: no git repository at %s", ErrRepo, repo)
	}
	// A repository can borrow objects from other folders through these
	// files, and git would follow them to wherever they point.
	for _, f := range []string{"alternates", "http-alternates"} {
		if _, err := os.Lstat(filepath.Join(objects, "info", f)); err == nil {
			return nil, fmt.Errorf("%w: it borrows objects from another place (objects/info/%s)", ErrRepo, f)
		}
	}
	// git follows a link under objects/ to wherever it points, so a
	// linked pack folder would hand over another repository's files under
	// this one's name and class; and a pipe there would hold git for ever.
	if err := plainTree(objects, hardLinks); err != nil {
		return nil, fmt.Errorf("%w: its objects folder %v", ErrRepo, err)
	}
	// The path goes into a list that git splits at ':' and may unquote.
	if strings.ContainsAny(objects, ":\"\n") {
		return nil, fmt.Errorf("%w: its path holds a character that cannot be passed on safely", ErrRepo)
	}
	own, err := os.MkdirTemp("", "coa-git-")
	if err != nil {
		return nil, err
	}
	s := &session{own: own, gitdir: gitdir, objects: objects}
	for _, d := range []string{"objects", "refs", "home"} {
		if err := os.Mkdir(filepath.Join(own, d), 0o700); err != nil {
			s.close()
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(own, "HEAD"), []byte("ref: refs/heads/none\n"), 0o600); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *session) close() { _ = os.RemoveAll(s.own) }

// maxObjectEntries bounds the walk of an objects folder.
const maxObjectEntries = 5_000_000

// plainTree walks root without following links and returns an error
// unless root is a folder that holds only folders and regular files. It
// is a look before the read, not a lock: a repository that is being
// changed by someone else while it is read is outside what this guards.
func plainTree(root string, hardLinks bool) error {
	n := 0
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return errors.New("cannot be walked")
		}
		if n++; n > maxObjectEntries {
			return errors.New("holds too many files")
		}
		t := d.Type()
		if !t.IsDir() && !t.IsRegular() {
			rel, _ := filepath.Rel(root, p)
			return fmt.Errorf("holds %q, which is not a plain file or folder (a link, a pipe or a device)", rel)
		}
		// A second name for the same file is a link too: a pack shared
		// with a neighbour repository by a hard link (git clone --local
		// makes these) would be read as this repository's own.
		if t.IsRegular() && !hardLinks {
			fi, err := d.Info()
			if err != nil {
				return errors.New("cannot be walked")
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Nlink > 1 {
				rel, _ := filepath.Rel(root, p)
				return fmt.Errorf("holds %q, which has another name elsewhere (a hard link; clone with --no-hardlinks, or allow hard links for a repository of your own)", rel)
			}
		}
		return nil
	})
}

// format writes our own configuration for the kind of object ids the
// repository uses: 64 digits mean SHA-256.
func (s *session) format(idLen int) error {
	cfg := "[core]\n\trepositoryformatversion = 0\n\tbare = true\n"
	if idLen == 64 {
		cfg = "[core]\n\trepositoryformatversion = 1\n\tbare = true\n[extensions]\n\tobjectformat = sha256\n"
	}
	return os.WriteFile(filepath.Join(s.own, "config"), []byte(cfg), 0o600)
}

// git runs the git program in our own empty repository with a fixed,
// small environment: no system or user configuration, no prompts, no
// pager, no optional locks, no replace objects and no transport, so a
// repository that keeps some objects on a remote cannot make this
// program fetch them (the read fails instead). Only commands that read
// stored objects are ever passed.
func (s *session) git(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
	full := append([]string{"--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "protocol.allow=never"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = s.own
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "HOME=" + filepath.Join(s.own, "home"), "TMPDIR=" + filepath.Join(s.own, "home"),
		"GIT_DIR=" + s.own, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + s.objects,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_PAGER=cat", "GIT_NO_LAZY_FETCH=1",
	}
	cmd.Stdin = stdin
	return cmd
}

// Limits on the repository's plain files that name commits.
const (
	maxRefFile    = 512
	maxPackedRefs = 64 << 20
	maxRefHops    = 5
)

// refName reports whether name is a plain reference name that stays
// inside the git folder.
func refName(name string) bool {
	if name == "" || len(name) > 250 || !filepath.IsLocal(filepath.FromSlash(name)) || strings.HasSuffix(name, ".lock") {
		return false
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("\\:?*[~^", r) {
			return false
		}
	}
	// HEAD or a name under refs/, with no "." or ".." part and no part
	// that starts with a dot: nothing else in the git folder is a
	// reference, and nothing else is opened.
	if name != "HEAD" && !strings.HasPrefix(name, "refs/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// readRef returns the object id a reference names, following "ref:" lines
// a few steps. It reads the reference's own file, and failing that the
// packed list. Found is false when the name is not there.
func (s *session) readRef(name string, hops int) (id string, found bool, err error) {
	if !refName(name) || hops > maxRefHops {
		return "", false, ErrRev
	}
	p := filepath.Join(s.gitdir, filepath.FromSlash(name))
	if fi, e := os.Lstat(p); e == nil && fi.Mode().IsRegular() && fi.Size() <= maxRefFile {
		b, e := os.ReadFile(p)
		if e != nil {
			return "", false, e
		}
		line := strings.TrimSpace(string(b))
		if rest, ok := strings.CutPrefix(line, "ref:"); ok {
			return s.readRef(strings.TrimSpace(rest), hops+1)
		}
		if hexID(line) {
			return line, true, nil
		}
		return "", false, fmt.Errorf("%w: %s does not hold a commit id", ErrRev, name)
	}
	// Looked at before it is opened: opening a pipe would wait for ever.
	pr := filepath.Join(s.gitdir, "packed-refs")
	if fi, e := os.Lstat(pr); e != nil {
		return "", false, nil
	} else if !fi.Mode().IsRegular() {
		return "", false, fmt.Errorf("%w: packed reference list not usable", ErrRev)
	}
	f, e := os.Open(pr)
	if e != nil {
		return "", false, nil
	}
	defer f.Close()
	if fi, e := f.Stat(); e != nil || !fi.Mode().IsRegular() || fi.Size() > maxPackedRefs {
		return "", false, fmt.Errorf("%w: packed reference list not usable", ErrRev)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		h, n, ok := strings.Cut(sc.Text(), " ")
		if ok && n == name && hexID(h) {
			return h, true, nil
		}
	}
	return "", false, sc.Err()
}

func out(cmd *exec.Cmd) ([]byte, error) {
	var errb bytes.Buffer
	cmd.Stderr = &errb
	b, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("git %s: %w: %s", cmd.Args[len(cmd.Args)-1], err, msg)
	}
	return b, nil
}

// maxTreeRecord is the longest listing entry that is read; a longer one
// (a path of several thousand bytes) is passed over.
const maxTreeRecord = 8 << 10

// treeWaitDelay is how long the listing's output may stay open after
// git itself has ended. A variable so that a test can shorten it.
var treeWaitDelay = 5 * time.Second

// eachRecord runs cmd and calls fn for every NUL-ended record of its
// output, without holding the output. rec is only valid during the call.
// Output that ends inside a record is an error.
// An entry longer than maxTreeRecord is reported with long set and no
// bytes. When fn fails, the program is ended and fn's error returned.
func eachRecord(cmd *exec.Cmd, fn func(rec []byte, long bool) error) error {
	var errb bytes.Buffer
	cmd.Stderr = &errb
	// The output comes through a pipe of this process, and Wait runs
	// beside the reading. So when the program has ended and another
	// process still holds its output open, Wait gives up after
	// treeWaitDelay and the reading ends with that error.
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.WaitDelay = treeWaitDelay
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return err
	}
	waited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = pw.CloseWithError(err) // nil: the reader sees the plain end
		waited <- err
	}()
	stop := func(e error) error {
		_ = cmd.Process.Kill()
		_ = pr.CloseWithError(e)
		<-waited
		return e
	}
	r := bufio.NewReaderSize(pr, maxTreeRecord)
	for {
		rec, err := r.ReadSlice(0)
		long := false
		for errors.Is(err, bufio.ErrBufferFull) {
			long = true
			rec, err = r.ReadSlice(0)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			// The program failed or its output stayed open: Wait's error.
			_ = stop(err)
			if errors.Is(err, exec.ErrWaitDelay) {
				// errb may still be written to by whatever holds the
				// output open, so it is not read here.
				return fmt.Errorf("git %s: output stayed open after git ended: %w", cmd.Args[len(cmd.Args)-1], err)
			}
			msg := strings.TrimSpace(errb.String())
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return fmt.Errorf("git %s: %w: %s", cmd.Args[len(cmd.Args)-1], err, msg)
		}
		end := err != nil
		if !end {
			rec = rec[:len(rec)-1]
		}
		if long {
			rec = nil
		}
		if end && (long || len(rec) > 0) {
			// Every entry ends with its mark; one without it was cut short.
			return stop(errors.New("tree: unexpected answer"))
		}
		if long || len(rec) > 0 {
			if e := fn(rec, long); e != nil {
				return stop(e)
			}
		}
		if end {
			break
		}
	}
	// The plain end is only seen after Wait returned without an error.
	<-waited
	return nil
}

func hexID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// Resolve returns the full id of the commit that rev names in repo, and
// its commit day. rev is "HEAD", a branch, a tag, a full reference name
// or a full commit id; it may not start with "-" or hold white space or
// control characters. Short ids and expressions such as "main~2" are not
// taken.
func Resolve(ctx context.Context, repo, rev string, o Options) (string, int64, error) {
	s, err := open(repo, o.HardLinks)
	if err != nil {
		return "", 0, err
	}
	defer s.close()
	return s.resolve(ctx, rev)
}

func (s *session) resolve(ctx context.Context, rev string) (string, int64, error) {
	if rev == "" || len(rev) > 250 || strings.HasPrefix(rev, "-") {
		return "", 0, ErrRev
	}
	for _, r := range rev {
		if r <= ' ' || r == 0x7f {
			return "", 0, ErrRev
		}
	}
	named := ""
	if hexID(rev) {
		named = rev
	} else {
		tries := []string{"refs/heads/" + rev, "refs/tags/" + rev}
		if rev == "HEAD" || strings.HasPrefix(rev, "refs/") {
			tries = []string{rev}
		}
		for _, name := range tries {
			id, found, err := s.readRef(name, 0)
			if err != nil {
				return "", 0, err
			}
			if found {
				named = id
				break
			}
		}
		if named == "" {
			return "", 0, fmt.Errorf("%w: no branch, tag or commit named %q", ErrRev, rev)
		}
	}
	if err := s.format(len(named)); err != nil {
		return "", 0, err
	}
	// A tag can name a tag object; this steps through to the commit.
	b, err := out(s.git(ctx, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", named+"^{commit}"))
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrRev, err)
	}
	id := strings.TrimSpace(string(b))
	if !hexID(id) || len(id) != len(named) {
		return "", 0, fmt.Errorf("%w: unexpected answer", ErrRev)
	}
	// The commit time is read from the stored commit itself.
	b, err = out(s.git(ctx, nil, "cat-file", "commit", id))
	if err != nil {
		return "", 0, err
	}
	secs, ok := committerTime(b)
	if !ok {
		return "", 0, fmt.Errorf("commit time: unexpected answer")
	}
	return id, secs / 86400, nil
}

// committerTime reads the time from the "committer" header line of a raw
// commit object: "committer <name> <mail> <seconds> <zone>". Only the
// header, which ends at the first empty line, is looked at, so nothing in
// the commit message can pass for it.
func committerTime(raw []byte) (int64, bool) {
	head, _, _ := bytes.Cut(raw, []byte("\n\n"))
	for _, line := range strings.Split(string(head), "\n") {
		if !strings.HasPrefix(line, "committer ") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 3 {
			return 0, false
		}
		secs, err := strconv.ParseInt(f[len(f)-2], 10, 64)
		if err != nil || secs < 0 || secs > 1<<40 {
			return 0, false
		}
		return secs, true
	}
	return 0, false
}

type entry struct {
	id, path string
	size     int64
}

func want(p string, o Options, exts map[string]bool) bool {
	if !exts[strings.ToLower(path.Ext(p))] {
		return false
	}
	if len(o.Prefixes) == 0 {
		return true
	}
	for _, pre := range o.Prefixes {
		pre = strings.Trim(path.Clean(pre), "/")
		if pre == "." || p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// Read returns the items of repo at rev.
func Read(ctx context.Context, repo, rev string, o Options) (Result, error) {
	res := Result{Skipped: map[string]int{}}
	if o.MaxFile <= 0 {
		o.MaxFile = DefaultMaxFile
	}
	if o.ChunkBytes == 0 {
		o.ChunkBytes = DefaultChunk
	}
	if o.ChunkBytes < 200 {
		return res, errors.New("chunk size must be at least 200 bytes")
	}
	if o.Class != record.Open && o.Class != record.Internal {
		o.Class = record.Unknown
	}
	if o.Exts == nil {
		o.Exts = DefaultExts
	}
	exts := map[string]bool{}
	for _, e := range o.Exts {
		exts[strings.ToLower(e)] = true
	}
	name := o.Name
	if name == "" {
		name = path.Base(strings.TrimSuffix(strings.TrimRight(strings.ReplaceAll(repo, "\\", "/"), "/"), "/.git"))
		name = strings.TrimSuffix(name, ".git")
	}
	s, err := open(repo, o.HardLinks)
	if err != nil {
		return res, err
	}
	defer s.close()
	if res.Commit, res.CommitDay, err = s.resolve(ctx, rev); err != nil {
		return res, err
	}
	// The tree: "<mode> <type> <id> <size>\t<path>" entries, NUL between.
	// The listing is read entry by entry, so its size in memory does not
	// grow with the number of files in the commit.
	var take []entry
	var total int64
	err = eachRecord(s.git(ctx, nil, "ls-tree", "-r", "-z", "--long", "--full-tree", res.Commit), func(rec []byte, long bool) error {
		if long {
			res.Skipped["path is too long"]++
			return nil
		}
		tab := bytes.IndexByte(rec, '\t')
		if tab < 0 {
			return errors.New("tree: unexpected answer")
		}
		f := strings.Fields(string(rec[:tab]))
		p := string(rec[tab+1:])
		if len(f) != 4 || !hexID(f[2]) {
			return errors.New("tree: unexpected answer")
		}
		switch {
		case f[1] != "blob" || (f[0] != "100644" && f[0] != "100755"):
			res.Skipped["not a regular file (link or submodule)"]++
			return nil
		case !utf8.ValidString(p) || strings.ContainsAny(p, "\n\r\t") || strings.ContainsRune(p, 0x7f):
			res.Skipped["path is not plain text"]++
			return nil
		case !want(p, o, exts):
			res.Skipped["not a selected type or folder"]++
			return nil
		}
		size, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			return errors.New("tree: unexpected answer")
		}
		if size > o.MaxFile {
			res.Skipped["larger than the file limit"]++
			return nil
		}
		if size == 0 {
			res.Skipped["empty"]++
			return nil
		}
		if total += size; total > MaxTotal {
			return fmt.Errorf("the selected files are larger than %d bytes together; narrow the folders or types", int64(MaxTotal))
		}
		if len(take) == MaxFiles {
			return fmt.Errorf("more than %d files selected; narrow the folders or types", MaxFiles)
		}
		take = append(take, entry{id: f[2], path: p, size: size})
		return nil
	})
	if err != nil {
		return res, err
	}
	sort.Slice(take, func(i, j int) bool { return take[i].path < take[j].path })
	// The contents, in one git process: ids in, "<id> blob <size>\n<bytes>\n" out.
	var ask bytes.Buffer
	for _, e := range take {
		ask.WriteString(e.id)
		ask.WriteByte('\n')
	}
	cmd := s.git(ctx, &ask, "cat-file", "--batch")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return res, err
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		return res, err
	}
	fail := func(e error) (Result, error) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Result{Skipped: res.Skipped}, e
	}
	rd := bufio.NewReaderSize(pipe, 1<<20)
	ids := map[string]bool{}
	for _, e := range take {
		head, err := rd.ReadString('\n')
		if err != nil {
			return fail(fmt.Errorf("contents of %s: %w", e.path, err))
		}
		h := strings.Fields(head)
		if len(h) != 3 || h[0] != e.id || h[1] != "blob" || h[2] != strconv.FormatInt(e.size, 10) {
			return fail(fmt.Errorf("contents of %s: unexpected answer", e.path))
		}
		body := make([]byte, e.size+1)
		if _, err := io.ReadFull(rd, body); err != nil || body[e.size] != '\n' {
			return fail(fmt.Errorf("contents of %s: cut short", e.path))
		}
		body = body[:e.size]
		if bytes.IndexByte(body, 0) >= 0 || !utf8.Valid(body) {
			res.Skipped["not text"]++
			continue
		}
		text := strings.ReplaceAll(string(body), "\r\n", "\n")
		if strings.TrimSpace(text) == "" {
			res.Skipped["empty"]++
			continue
		}
		short := res.Commit[:12]
		it := record.Item{}
		isNote := false
		ext := strings.ToLower(path.Ext(e.path))
		if o.Notes && (ext == ".md" || ext == ".markdown") {
			if n, err := brainnote.ParseMax(text, int(o.MaxFile)); err == nil && n.ID != "" {
				it, isNote = n, true
				c := stricter(it.Class, o.Class)
				if c != it.Class && (it.Class == record.Open || it.Class == record.Internal) {
					res.Tightened++
				}
				it.Class = c
			}
		}
		if !isNote {
			it = record.Item{
				ID: "git:" + e.path, Kind: "knowledge", Status: "active", Class: o.Class,
				Title: title(e.path, ext, text), Text: strings.TrimSpace(text),
				CreatedDay: res.CommitDay, // not VerifiedDay: no reviewer confirmed it
			}
		}
		if it.Source == "" || !isNote {
			it.Source = name + "@" + short + ":" + e.path
		}
		if ids[it.ID] {
			res.Skipped["duplicate id"]++
			continue
		}
		ids[it.ID] = true
		res.Files++
		res.Items = append(res.Items, brainnote.Chunks(it, o.ChunkBytes)...)
	}
	if err := cmd.Wait(); err != nil {
		return Result{Skipped: res.Skipped}, fmt.Errorf("git cat-file: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	// Links to notes that are not in this read are dropped, as the shelf
	// exporter does; chunk ids are checked for clashes with file ids.
	all := map[string]bool{}
	for _, it := range res.Items {
		if all[it.ID] {
			return Result{Skipped: res.Skipped}, fmt.Errorf("two items share the id %q", it.ID)
		}
		all[it.ID] = true
	}
	for i := range res.Items {
		kept := res.Items[i].Links[:0]
		for _, l := range res.Items[i].Links {
			if ids[l.To] {
				kept = append(kept, l)
			}
		}
		res.Items[i].Links = kept
	}
	return res, nil
}

// title is the first Markdown heading of a Markdown file, cut to a line,
// with the path in front; for any other file it is the path.
func title(p, ext, text string) string {
	if ext == ".md" || ext == ".markdown" {
		for _, line := range strings.SplitN(text, "\n", 200) {
			if h := strings.TrimSpace(strings.TrimLeft(line, "#")); strings.HasPrefix(line, "#") && h != "" {
				if len(h) > 120 {
					h = strings.ToValidUTF8(h[:120], "")
				}
				h = strings.Map(func(r rune) rune {
					if r < ' ' || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 {
						return ' '
					}
					return r
				}, h)
				return h + " (" + p + ")"
			}
		}
	}
	return p
}

// stricter returns the more closed of two source classes: unknown, then
// internal, then open. Anything that is not open or internal is unknown.
func stricter(a, b record.SourceClass) record.SourceClass {
	rank := func(c record.SourceClass) int {
		switch c {
		case record.Open:
			return 2
		case record.Internal:
			return 1
		}
		return 0
	}
	if rank(a) <= rank(b) {
		if rank(a) == 0 {
			return record.Unknown
		}
		return a
	}
	if rank(b) == 0 {
		return record.Unknown
	}
	return b
}
