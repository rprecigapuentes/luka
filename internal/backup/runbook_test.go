package backup_test

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// The runbook is docs/restore-from-backup.md. These tests run its commands
// against a synthetic copy built in code (R39.2-R39.5).

const runbookPath = "../../docs/restore-from-backup.md"

func readRunbook(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(runbookPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// buildLuka compiles the real CLI, so the test runs the commands as written.
func buildLuka(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "luka")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/rprecigapuentes/luka/cmd/luka")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// runLuka runs the binary with no LUKA_* variable inherited and returns its
// exit code, stdout and stderr.
func runLuka(t *testing.T, bin string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "LUKA_") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return code, out.String(), errOut.String()
}

// restoreFromRunbook follows steps 1-4 of the runbook on a daily copy and
// returns the new database path.
func restoreFromRunbook(t *testing.T, bin string, e *env, copyName string) string {
	t.Helper()
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("tar is not installed")
	}
	work := t.TempDir()
	// Step 2: copy the file before touching it.
	archive, err := os.ReadFile(e.path("daily", copyName))
	if err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(work, "luka.tar")
	writeFile(t, tarPath, archive, 0600)
	// Step 3: extract into an empty directory with tar.
	restore := filepath.Join(work, "restore")
	if err := os.Mkdir(restore, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("tar", "-xf", tarPath, "-C", restore).CombinedOutput(); err != nil {
		t.Fatalf("tar -xf: %v\n%s", err, out)
	}
	for _, n := range []string{"manifest.json", "checksums.json"} {
		if _, err := os.Stat(filepath.Join(restore, n)); err != nil {
			t.Fatalf("the extracted copy lacks %s: %v", n, err)
		}
	}
	// Step 4: import into a database that does not exist yet.
	db := filepath.Join(work, "luka-restored.db")
	if code, _, errOut := runLuka(t, bin, "import", "--db", db, restore); code != 0 {
		t.Fatalf("luka import exited %d: %s", code, errOut)
	}
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("no database after import: %v", err)
	}
	if _, err := os.Stat(db + ".importing"); !os.IsNotExist(err) {
		t.Fatalf("the temporary import file was left behind (%v)", err)
	}
	return db
}

func TestRunbookRestoreSteps(t *testing.T) { // R39.2
	doc := readRunbook(t)
	for _, cmd := range []string{
		"luka backup status",
		"sha256sum",
		"tar -xf",
		"luka import --db",
		"luka serve",
		"luka token create",
		"--scope export",
		"luka backup pull",
		"--accept-regression",
		"LUKA_PUBLIC_URL", "LUKA_OWNER_PASSWORD_HASH", "LUKA_SESSION_KEY",
	} {
		if !strings.Contains(doc, cmd) {
			t.Errorf("the runbook does not mention %q", cmd)
		}
	}

	low, _, _ := ledgers(t)
	e := newEnv(t, low)
	e.seedDaily(low.archive, "2026-12-24")
	bin := buildLuka(t)

	// Step 1: luka backup status finds the copy.
	code, out, errOut := runLuka(t, bin, "backup", "status", "--dir", e.dir)
	if code != 0 || !strings.Contains(out, "luka-2026-12-24.tar") {
		t.Fatalf("luka backup status: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// Step 2: the sha256 of the file is the one of the archive.
	b, err := os.ReadFile(e.path("daily", "luka-2026-12-24.tar"))
	if err != nil || sum(b) != low.sha {
		t.Fatalf("the copy does not hash to the archive's sha256 (%v)", err)
	}

	db := restoreFromRunbook(t, bin, e, "luka-2026-12-24.tar")

	// Step 4: import refuses a database that already has data.
	restore := filepath.Join(filepath.Dir(db), "restore")
	code, _, errOut = runLuka(t, bin, "import", "--db", db, restore)
	if code == 0 || !strings.Contains(errOut, "empty database") {
		t.Fatalf("a second import into the same database: exit %d, stderr %q", code, errOut)
	}

	// Step 6: the export token is created again on the restored database.
	code, out, errOut = runLuka(t, bin, "token", "create", "--db", db, "--scope", "export", "--days", "1", "--label", "runbook")
	if code != 0 || !strings.Contains(out, "id: ") || !strings.Contains(out, "token: ") {
		t.Fatalf("luka token create: exit %d, stderr %q", code, errOut)
	}
	// Step 6 and 7 also depend on the CLI knowing these commands and flags.
	if code, _, errOut = runLuka(t, bin, "backup", "pull"); code != 2 || !strings.Contains(errOut, "--accept-regression") {
		t.Fatalf("luka backup pull usage: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut = runLuka(t, bin, "serve"); code != 1 || !strings.Contains(errOut, "LUKA_PUBLIC_URL") {
		t.Fatalf("luka serve without configuration: exit %d, stderr %q", code, errOut)
	}
}

func TestRestoredFiguresMatch(t *testing.T) { // R39.3
	_, mid, _ := ledgers(t)
	e := newEnv(t, mid)
	e.seedDaily(mid.archive, "2026-12-24")
	db := restoreFromRunbook(t, buildLuka(t), e, "luka-2026-12-24.tar")

	ctx := context.Background()
	open := func(path string) *service.Service {
		s, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return service.New(s, service.WithClock(fixedClock))
	}
	src, restored := open(mid.srcDB), open(db)

	wantBal, err := src.Balances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotBal, err := restored.Balances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(wantBal.Accounts) == 0 || len(wantBal.Totals) == 0 {
		t.Fatalf("the fixture has no balances to compare: %+v", wantBal)
	}
	if !reflect.DeepEqual(wantBal, gotBal) {
		t.Fatalf("balances or net worth differ\nsource:   %+v\nrestored: %+v", wantBal, gotBal)
	}
	for _, date := range []string{"2026-12-16", "2026-12-20"} {
		wantWeek, err := src.WeekAllowance(ctx, date)
		if err != nil {
			t.Fatal(err)
		}
		gotWeek, err := restored.WeekAllowance(ctx, date)
		if err != nil {
			t.Fatal(err)
		}
		if wantWeek.Allowance == "" || wantWeek != gotWeek {
			t.Fatalf("allowance week of %s differs\nsource:   %+v\nrestored: %+v", date, wantWeek, gotWeek)
		}
	}
}

// ---- data hygiene (R39.4) and fake-server-only (R39.5) -----------------------

// fixtureAllowList names every file allowed under internal/backup/testdata.
// Backup tests build their data in code, so today none is allowed.
var fixtureAllowList = map[string]bool{}

// docProblems reports what a committed document must not contain: an IP
// address, a URL whose host is not a placeholder or an example host, or a
// token that looks like a luka personal access token.
func docProblems(text string) []string {
	var out []string
	if re := regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`); re.MatchString(text) {
		out = append(out, "an IP address: "+re.FindString(text))
	}
	urlRe := regexp.MustCompile(`https?://[^\s)"'` + "`" + `]+`)
	for _, u := range urlRe.FindAllString(text, -1) {
		rest := u[strings.Index(u, "://")+3:]
		host := rest
		if i := strings.IndexAny(host, "/:?#"); i >= 0 {
			host = host[:i]
		}
		if strings.HasPrefix(host, "<") || host == "example.com" || strings.HasSuffix(host, ".example.com") ||
			host == "example.org" || host == "example.net" || host == "example.invalid" {
			continue
		}
		out = append(out, "a URL that is not a placeholder: "+u)
	}
	// The prefix is joined at run time so that this file holds no such literal.
	if re := regexp.MustCompile(`luka` + `_pat_[A-Za-z0-9_-]{8,}`); re.MatchString(text) {
		out = append(out, "a token")
	}
	return out
}

func TestNoRealDataInFixtures(t *testing.T) { // R39.4
	err := filepath.Walk("testdata", func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, _ := filepath.Rel("testdata", p)
		if !fixtureAllowList[filepath.ToSlash(rel)] {
			t.Errorf("testdata/%s is not in the fixture allow-list: backup tests build their data in code", rel)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if p := docProblems(readRunbook(t)); len(p) > 0 {
		t.Errorf("the runbook contains %v", p)
	}

	// The scanner must catch what it claims to: bad input built at run time.
	scheme := "ht" + "tp://"
	token := "luka" + "_pat_" + randHex(16)
	for name, bad := range map[string]string{
		"ip":    "connect to " + strings.Join([]string{"10", "1", "2", "3"}, "."),
		"url":   "open " + scheme + "backup.internal/v1/export",
		"token": "Authorization " + token,
	} {
		if len(docProblems(bad)) == 0 {
			t.Errorf("the scanner missed %s", name)
		}
	}
	if p := docProblems("https://<host>/v1/export and https://example.invalid/x"); len(p) != 0 {
		t.Errorf("the scanner refused placeholders: %v", p)
	}
}

// loopbackHost reports whether a URL host may be dialed by a test.
func loopbackHost(host string) bool {
	if host == "localhost" || host == "example.invalid" || host == "" || strings.HasPrefix(host, "<") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// networkProblems scans one Go test file. A URL literal whose host is not
// loopback is accepted only inside a function that uses the in-memory
// transport rtFunc, which never dials; direct dialing calls are never accepted.
func networkProblems(fset *token.FileSet, f *ast.File) []string {
	var out []string
	urlRe := regexp.MustCompile(`https?://[^\s"'` + "`" + `]*`)
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		inMemory := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "rtFunc" {
				inMemory = true
			}
			return true
		})
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(x.Value)
				if err != nil {
					return true
				}
				for _, m := range urlRe.FindAllString(s, -1) {
					u, err := url.Parse(m)
					if err != nil || (!loopbackHost(u.Hostname()) && !inMemory) {
						out = append(out, fset.Position(x.Pos()).String()+": "+m)
					}
				}
			case *ast.SelectorExpr:
				if pkg, ok := x.X.(*ast.Ident); ok {
					switch pkg.Name + "." + x.Sel.Name {
					case "http.Get", "http.Post", "http.Head", "http.PostForm", "http.DefaultClient", "http.DefaultTransport", "net.Dial", "net.DialTimeout":
						out = append(out, fset.Position(x.Pos()).String()+": "+pkg.Name+"."+x.Sel.Name)
					}
				}
			}
			return true
		})
	}
	return out
}

func TestFakeServerOnly(t *testing.T) { // R39.5
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files found (%v)", err)
	}
	for _, name := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range networkProblems(fset, f) {
			t.Errorf("a test may reach a real host: %s", p)
		}
	}

	// The scanner must catch what it claims to: source built at run time.
	src := "package x\nfunc f() { _ = \"" + "ht" + "tps://backup.internal/v1\"; _ = http.Get }\nfunc g() { _ = \"" + "ht" + "tp://127.0.0.1:1/v1\" }\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := networkProblems(fset, f); len(got) != 2 {
		t.Errorf("the scanner found %v, want the remote URL and the http.Get call", got)
	}
}
