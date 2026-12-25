package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/store"
)

// maxFormat is the newest archive format this client reads (export.Import).
const maxFormat = 4

var (
	dailyRe   = regexp.MustCompile(`^luka-\d{4}-\d{2}-\d{2}\.tar$`)
	monthlyRe = regexp.MustCompile(`^luka-\d{4}-\d{2}\.tar$`)
	machineRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// ResolveMachine returns the machine name (R37.0): name when given, which must
// be 1 to 64 characters of [A-Za-z0-9._-] or an error is returned; otherwise
// the host name from hostname, with every character outside that set replaced
// by '-' and cut to 64 characters; an empty result or a hostname error is an
// error.
func ResolveMachine(name string, hostname func() (string, error)) (string, error) {
	if name != "" {
		if !machineRe.MatchString(name) {
			return "", errors.New("backup: invalid machine name: use 1 to 64 characters of A-Z a-z 0-9 . _ -")
		}
		return name, nil
	}
	h, err := hostname()
	if err != nil {
		return "", fmt.Errorf("backup: machine name: host name: %w", err)
	}
	var b strings.Builder
	for _, r := range h {
		if r < 0x80 && machineRe.MatchString(string(r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	if out == "" {
		return "", errors.New("backup: machine name: the host name is empty; pass --machine")
	}
	return out, nil
}

// puller holds one pull's state.
type puller struct {
	o       Options
	log     *slog.Logger
	now     time.Time
	machine string
	token   string
	client  *http.Client
	h       Hooks
	warn    []string
	// ackWarn holds acknowledgement failures: reported to the caller but not
	// recorded as last_failure, which last_ack covers.
	ackWarn []string
	lastAck *stateAck
}

// Pull downloads, verifies and rotates one copy. See the package comment.
func Pull(ctx context.Context, o Options) (Result, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	p := &puller{o: o, log: o.Logger, now: o.Now(), h: o.Hooks}
	if p.log == nil {
		p.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	machine, err := ResolveMachine(o.Machine, os.Hostname)
	if err != nil {
		return Result{}, err
	}
	p.machine = machine
	if err := checkURL(o.URL); err != nil {
		return Result{}, err
	}
	if p.token, err = readToken(o.TokenFile); err != nil {
		return Result{}, err
	}
	if o.Dir == "" {
		return Result{}, errors.New("backup: no backup directory")
	}
	c := http.Client{}
	if o.Client != nil {
		c = *o.Client
	}
	if c.CheckRedirect == nil {
		// A redirect could carry the token somewhere the user did not name.
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	p.client = &c

	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	if err := os.MkdirAll(o.Dir, 0700); err != nil {
		return Result{}, fmt.Errorf("backup: create %s: %w", o.Dir, err)
	}
	f, err := os.OpenFile(filepath.Join(o.Dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Result{}, fmt.Errorf("backup: lock: %w", err)
	}
	defer func() { _ = f.Close() }() // closing releases the flock
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return Result{Locked: true, Message: "another pull is already running on this directory"}, nil
		}
		return Result{}, fmt.Errorf("backup: lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	p.cleanStale()
	day := p.now.Format("2006-01-02")
	todayName := "luka-" + day + ".tar"
	if _, err := os.Stat(filepath.Join(o.Dir, "daily", todayName)); err == nil {
		p.log.Info("today's copy exists", "file", todayName)
		res := Result{Skipped: true, File: todayName, Message: "today's copy " + todayName + " already exists; nothing to do"}
		p.retryAck(ctx, todayName)
		res.Warnings = append(res.Warnings, p.warn...)
		res.Warnings = append(res.Warnings, p.ackWarn...)
		return res, nil
	}

	res, err := p.run(ctx)
	st := loadState(o.Dir)
	if err != nil {
		st.LastFailure = &stateProblem{Time: p.now.Format(time.RFC3339), Message: err.Error()}
		if werr := writeState(o.Dir, st); werr != nil {
			p.log.Warn("state.json not written", "error", werr)
		}
		res.Warnings = append(res.Warnings, p.warn...)
		return res, err
	}
	st.LastGood = &stateGood{Time: p.now.Format(time.RFC3339), File: res.File, Revision: res.Revision, SHA256: res.SHA256}
	st.LastFailure = nil
	if p.lastAck != nil {
		st.LastAck = p.lastAck
	}
	if len(p.warn) > 0 {
		st.LastFailure = &stateProblem{Time: p.now.Format(time.RFC3339), Message: strings.Join(p.warn, "; ")}
	}
	if werr := writeState(o.Dir, st); werr != nil {
		p.warn = append(p.warn, "state.json not written: "+werr.Error())
	}
	res.Warnings = append(res.Warnings, p.warn...)
	res.Warnings = append(res.Warnings, p.ackWarn...)
	return res, nil
}

// ackEnabled says whether this pull acknowledges at all (R37.1).
func (p *puller) ackEnabled() bool { return p.o.Ack != nil || p.o.AckURL != "" }

// acknowledge sends the acknowledgement of the archive sha verified at at, by
// the hook when set and by the network otherwise, and records the outcome in
// p.lastAck. A failure never fails the pull (R37.1b).
func (p *puller) acknowledge(ctx context.Context, sha string, verified time.Time) {
	info := AckInfo{Machine: p.machine, SHA256: sha, VerifiedAt: verified}
	var err error
	if p.o.Ack != nil {
		err = p.o.Ack(ctx, info)
	} else {
		err = p.postAck(ctx, info)
	}
	a := &stateAck{Time: p.now.Format(time.RFC3339), OK: err == nil, SHA256: sha}
	if err != nil {
		a.Message = strings.ReplaceAll(err.Error(), p.token, "[token]")
		p.ackWarn = append(p.ackWarn, "acknowledgement failed: "+a.Message)
	}
	p.lastAck = a
}

// retryAck acknowledges today's copy again when state.json records a failed
// acknowledgement of exactly that copy, using the original verification time
// (R37.1c). It never downloads and never fails.
func (p *puller) retryAck(ctx context.Context, todayName string) {
	if !p.ackEnabled() {
		return
	}
	st := loadState(p.o.Dir)
	if st.LastAck == nil || st.LastAck.OK || st.LastGood == nil ||
		st.LastGood.File != todayName || st.LastAck.SHA256 != st.LastGood.SHA256 {
		return
	}
	verified, err := time.Parse(time.RFC3339, st.LastGood.Time)
	if err != nil {
		return
	}
	p.acknowledge(ctx, st.LastGood.SHA256, verified)
	st.LastAck = p.lastAck
	if err := writeState(p.o.Dir, st); err != nil {
		p.log.Warn("state.json not written", "error", err)
		p.ackWarn = append(p.ackWarn, "state.json not written: "+err.Error())
	}
}

// postAck sends the acknowledgement to AckURL with the bearer token only in
// the header. Any 2xx answer is success.
func (p *puller) postAck(ctx context.Context, a AckInfo) error {
	body, err := json.Marshal(map[string]string{
		"machine": a.Machine, "archive_sha256": a.SHA256, "verified_at": a.VerifiedAt.Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.o.AckURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad acknowledgement URL")
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is not needed in the message
		}
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	return nil
}

// cleanStale removes the temporaries of an earlier run; the caller holds the lock.
func (p *puller) cleanStale() {
	es, err := os.ReadDir(p.o.Dir)
	if err != nil {
		return
	}
	for _, e := range es {
		if strings.HasPrefix(e.Name(), "tmp-") {
			_ = os.RemoveAll(filepath.Join(p.o.Dir, e.Name()))
		}
	}
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return errors.New("backup: the URL must be an absolute https URL (plain http only for localhost or a loopback address)")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return errors.New("backup: the URL must use https (plain http only for localhost or a loopback address)")
}

func readToken(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("backup: token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("backup: token file is not a regular file")
	}
	if info.Mode().Perm()&0077 != 0 {
		return "", errors.New("backup: token file must not be accessible by group or others (chmod 600)")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("backup: token file: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", errors.New("backup: token file is empty")
	}
	return t, nil
}

// run does everything after the lock: download, verify, guard and rotate.
func (p *puller) run(ctx context.Context) (Result, error) {
	dir := p.o.Dir
	tmp, err := os.MkdirTemp(dir, "tmp-")
	if err != nil {
		return Result{}, fmt.Errorf("backup: temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	archive := filepath.Join(tmp, "archive.tar")
	sha, err := p.download(ctx, archive)
	if err != nil {
		return Result{}, err
	}
	extract := filepath.Join(tmp, "extract")
	if err := os.Mkdir(extract, 0700); err != nil {
		return Result{}, err
	}
	if err := p.extract(archive, extract); err != nil {
		return Result{}, err
	}
	m, err := verifyChecksums(extract)
	if err != nil {
		return Result{}, err
	}

	db, err := store.Open(filepath.Join(tmp, "verify.db"))
	if err != nil {
		return Result{}, fmt.Errorf("backup: throwaway database: %w", err)
	}
	defer func() { _ = db.Close() }()
	supported, err := db.SchemaVersion(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("backup: throwaway database: %w", err)
	}
	if m.Format > maxFormat || m.SchemaVersion > supported {
		return Result{}, fmt.Errorf("%w: the archive has format %d and schema %d, this client reads format %d and schema %d",
			ErrClientTooOld, m.Format, m.SchemaVersion, maxFormat, supported)
	}
	if err := export.Import(ctx, db, extract); err != nil {
		return Result{}, fmt.Errorf("backup: verification: import: %w", err)
	}
	again := filepath.Join(tmp, "reexport")
	if err := os.Mkdir(again, 0700); err != nil {
		return Result{}, err
	}
	if p.h.ReExport != nil {
		err = p.h.ReExport(ctx, db, again, p.now)
	} else {
		err = export.Export(ctx, db, again, p.now)
	}
	if err != nil {
		return Result{}, fmt.Errorf("backup: verification: export: %w", err)
	}
	if err := compareExports(extract, again); err != nil {
		return Result{}, fmt.Errorf("backup: verification: %w", err)
	}

	day := p.now.Format("2006-01-02")
	name := "luka-" + day + ".tar"
	res := Result{File: name, Revision: m.Revision, SHA256: sha}

	if ref, ok := p.newestRevision(); ok && m.Revision < ref && !p.o.AcceptRegression {
		return p.quarantine(archive, res, ref)
	}

	if p.h.BeforeRename != nil {
		if err := p.h.BeforeRename(archive); err != nil {
			return Result{}, err
		}
	}
	if err := p.syncFile(archive); err != nil {
		return Result{}, fmt.Errorf("backup: sync archive: %w", err)
	}
	daily := filepath.Join(dir, "daily")
	if err := os.MkdirAll(daily, 0700); err != nil {
		return Result{}, err
	}
	final := filepath.Join(daily, name)
	if err := p.rename(archive, final); err != nil {
		return Result{}, fmt.Errorf("backup: place copy: %w", err)
	}
	p.syncDirWarn(daily)

	p.placeMonthly(tmp, final)
	p.retain(daily, dailyRe, DailyKept)
	p.retain(filepath.Join(dir, "monthly"), monthlyRe, MonthlyKept)

	if p.ackEnabled() {
		p.acknowledge(ctx, sha, p.now)
	}
	res.Downloaded = true
	res.Message = fmt.Sprintf("downloaded %s (revision %d, sha256 %s)", name, m.Revision, sha)
	return res, nil
}

// download fetches the archive into path and returns its sha256 after checking
// it against the server's header (R35.1-R35.2b, R35.7).
func (p *puller) download(ctx context.Context, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.o.URL, nil)
	if err != nil {
		return "", errors.New("backup: bad URL")
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/x-tar")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("backup: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("backup: the server answered %s", resp.Status)
	}
	want := strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Luka-Archive-SHA256")))
	if want == "" {
		return "", errors.New("backup: the response has no X-Luka-Archive-SHA256 header")
	}
	max := p.o.MaxBytes
	if resp.ContentLength > max {
		return "", fmt.Errorf("backup: the archive is larger than the %d byte cap", max)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, max+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("backup: download: %w", err)
	}
	if n > max {
		return "", fmt.Errorf("backup: the archive is larger than the %d byte cap", max)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return "", errors.New("backup: the archive's sha256 does not match X-Luka-Archive-SHA256")
	}
	return got, nil
}

func (p *puller) extract(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := export.ReadArchive(f, dir); err != nil {
		return fmt.Errorf("backup: extract: %w", err)
	}
	return nil
}

// quarantine saves a regressed archive in D/quarantine and fails (R35.11).
func (p *puller) quarantine(archive string, res Result, ref int64) (Result, error) {
	qdir := filepath.Join(p.o.Dir, "quarantine")
	if err := os.MkdirAll(qdir, 0700); err != nil {
		return Result{}, err
	}
	if err := p.syncFile(archive); err != nil {
		return Result{}, err
	}
	if err := p.rename(archive, filepath.Join(qdir, res.File)); err != nil {
		return Result{}, fmt.Errorf("backup: quarantine: %w", err)
	}
	p.syncDirWarn(qdir)
	p.retain(qdir, dailyRe, QuarantineKept)
	res.Quarantined = true
	res.Message = fmt.Sprintf("archive revision %d is below the newest kept copy's %d; saved in quarantine/%s", res.Revision, ref, res.File)
	return res, fmt.Errorf("%w: revision %d, newest kept copy %d; saved in quarantine/%s (use --accept-regression after restoring the server from an older copy)",
		ErrRegression, res.Revision, ref, res.File)
}

// newestRevision is the manifest revision of the newest daily copy that can be read.
func (p *puller) newestRevision() (int64, bool) {
	names := listMatching(filepath.Join(p.o.Dir, "daily"), dailyRe)
	for i := len(names) - 1; i >= 0; i-- {
		rev, err := copyRevision(filepath.Join(p.o.Dir, "daily", names[i]))
		if err == nil {
			return rev, true
		}
		p.log.Warn("cannot read the revision of a kept copy", "file", names[i], "error", err)
	}
	return 0, false
}

// placeMonthly links or copies the new daily copy to monthly/ when its month has none (R36.2).
func (p *puller) placeMonthly(tmp, daily string) {
	monthly := filepath.Join(p.o.Dir, "monthly")
	name := "luka-" + p.now.Format("2006-01") + ".tar"
	final := filepath.Join(monthly, name)
	if _, err := os.Lstat(final); err == nil {
		return
	}
	if err := os.MkdirAll(monthly, 0700); err != nil {
		p.warn = append(p.warn, "monthly copy: "+err.Error())
		return
	}
	link := os.Link
	if p.h.Link != nil {
		link = p.h.Link
	}
	if err := link(daily, final); err != nil {
		p.log.Info("link failed, copying", "error", err)
		part := filepath.Join(tmp, "monthly.tmp")
		if err := copyFile(daily, part); err != nil {
			p.warn = append(p.warn, "monthly copy: "+err.Error())
			return
		}
		if err := p.syncFile(part); err != nil {
			p.warn = append(p.warn, "monthly copy: "+err.Error())
			return
		}
		if err := p.rename(part, final); err != nil {
			p.warn = append(p.warn, "monthly copy: "+err.Error())
			return
		}
	}
	p.syncDirWarn(monthly)
}

// retain keeps the n newest files of dir matching re and removes the rest.
func (p *puller) retain(dir string, re *regexp.Regexp, n int) {
	names := listMatching(dir, re)
	for len(names) > n {
		path := filepath.Join(dir, names[0])
		names = names[1:]
		remove := os.Remove
		if p.h.Remove != nil {
			remove = p.h.Remove
		}
		if err := remove(path); err != nil {
			p.warn = append(p.warn, fmt.Sprintf("could not delete %s: %v", filepath.Base(path), err))
		}
	}
}

// listMatching returns the regular files of dir whose names match re, oldest first.
func listMatching(dir string, re *regexp.Regexp) []string {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		if re.MatchString(e.Name()) && e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (p *puller) syncFile(path string) error {
	if p.h.SyncFile != nil {
		return p.h.SyncFile(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (p *puller) syncDir(dir string) error {
	if p.h.SyncDir != nil {
		return p.h.SyncDir(dir)
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

func (p *puller) syncDirWarn(dir string) {
	if err := p.syncDir(dir); err != nil {
		p.warn = append(p.warn, fmt.Sprintf("could not sync %s: %v", filepath.Base(dir), err))
	}
}

func (p *puller) rename(oldpath, newpath string) error {
	if p.h.Rename != nil {
		return p.h.Rename(oldpath, newpath)
	}
	return os.Rename(oldpath, newpath)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
