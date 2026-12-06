package db

// Inventory of the server's SQL: every string expression of the Go code (internal/, cmd/,
// excluding tests) that starts with a SQL keyword, concatenations and constants resolved. The
// parts that are not constants (computed values, strings.Builder) stay marked ⟪expr⟫: the
// text is then a template, not a complete query.
//
//	GO_DOCKER_ARGS="-e BF_SQL_INVENTORY_OUT=/src/data/diff/pg/inventaire.txt" \
//	    scripts/go.sh test ./internal/db -run TestSQLInventory

import (
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// sqlSite is a SQL string found in the code.
type sqlSite struct {
	SQL     string // text, template if Dynamic
	File    string // path relative to the repository root
	Line    int
	Dynamic bool // contains non-constant parts (⟪…⟫)
}

const (
	markOpen  = "⟪"
	markClose = "⟫"
)

var sqlStartRe = regexp.MustCompile(`(?is)^\s*\(?\s*(SELECT|INSERT|UPDATE|DELETE|CREATE|ALTER|DROP|WITH|PRAGMA|REPLACE|BEGIN|COMMIT|ROLLBACK|VACUUM|ANALYZE|SAVEPOINT|RELEASE)\b`)

// routeRe matches an http.ServeMux pattern ("DELETE /admin/…"), not SQL.
var routeRe = regexp.MustCompile(`^(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS) /`)

// repoRoot returns the repository root, seen from internal/db.
func repoRoot(t testing.TB) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// goPackage holds the files of a directory and their string constants.
type goPackage struct {
	dir     string
	files   []*ast.File
	names   []string            // relative paths
	consts  map[string]ast.Expr // name -> expression (string const and var, package level)
	imports map[*ast.File]map[string]string
}

// extractSQL collects the SQL of all the production Go files under internal/ and cmd/.
func extractSQL(t testing.TB) []sqlSite {
	t.Helper()
	root := repoRoot(t)
	modPath := "bfserver"
	pkgs := map[string]*goPackage{} // import path -> package
	fset := gotoken.NewFileSet()
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, de fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if de.IsDir() {
				if de.Name() == "testdata" || strings.HasPrefix(de.Name(), ".") || strings.HasPrefix(de.Name(), "_") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := goparser.ParseFile(fset, path, nil, goparser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			dir := filepath.ToSlash(filepath.Dir(rel))
			imp := modPath + "/" + dir
			p := pkgs[imp]
			if p == nil {
				p = &goPackage{dir: dir, consts: map[string]ast.Expr{}, imports: map[*ast.File]map[string]string{}}
				pkgs[imp] = p
			}
			p.files = append(p.files, f)
			p.names = append(p.names, filepath.ToSlash(rel))
			im := map[string]string{}
			for _, is := range f.Imports {
				path, _ := strconv.Unquote(is.Path.Value)
				name := path[strings.LastIndex(path, "/")+1:]
				if is.Name != nil {
					name = is.Name.Name
				}
				im[name] = path
			}
			p.imports[f] = im
			for _, decl := range f.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || (gd.Tok != gotoken.CONST && gd.Tok != gotoken.VAR) {
					continue
				}
				for _, spec := range gd.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							p.consts[n.Name] = vs.Values[i]
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	var sites []sqlSite
	seen := map[string]bool{}
	for _, p := range pkgs {
		for fi, f := range p.files {
			ev := &strEval{pkgs: pkgs, pkg: p, file: f}
			ast.Inspect(f, func(n ast.Node) bool {
				e, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				if !isStringChain(e) {
					return true
				}
				// Maximal expression: we do not descend into its operands.
				s, dyn := ev.eval(e, 0)
				if sqlStartRe.MatchString(s) && !routeRe.MatchString(s) {
					key := p.names[fi] + "\x00" + s
					if !seen[key] {
						seen[key] = true
						sites = append(sites, sqlSite{SQL: s, File: p.names[fi], Line: fset.Position(e.Pos()).Line, Dynamic: dyn})
					}
				}
				return false
			})
		}
	}
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].File != sites[j].File {
			return sites[i].File < sites[j].File
		}
		return sites[i].Line < sites[j].Line
	})
	return sites
}

// isStringChain reports a string literal, or a concatenation that contains one.
func isStringChain(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return x.Kind == gotoken.STRING
	case *ast.BinaryExpr:
		return x.Op == gotoken.ADD && (isStringChain(x.X) || isStringChain(x.Y))
	case *ast.ParenExpr:
		return isStringChain(x.X)
	}
	return false
}

// strEval evaluates a string expression, constants included.
type strEval struct {
	pkgs map[string]*goPackage
	pkg  *goPackage
	file *ast.File
}

func (ev *strEval) eval(e ast.Expr, depth int) (string, bool) {
	if depth > 20 {
		return markOpen + "…" + markClose, true
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == gotoken.STRING {
			s, err := strconv.Unquote(x.Value)
			if err == nil {
				return s, false
			}
		}
		if x.Kind == gotoken.INT {
			return x.Value, false
		}
	case *ast.ParenExpr:
		return ev.eval(x.X, depth+1)
	case *ast.BinaryExpr:
		if x.Op == gotoken.ADD {
			a, da := ev.eval(x.X, depth+1)
			b, db := ev.eval(x.Y, depth+1)
			return a + b, da || db
		}
	case *ast.Ident:
		if v, ok := ev.pkg.consts[x.Name]; ok && isConstString(v) {
			return ev.eval(v, depth+1)
		}
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			if path, ok := ev.pkg.imports[ev.file][id.Name]; ok {
				if p := ev.pkgs[path]; p != nil {
					if v, ok := p.consts[x.Sel.Name]; ok && isConstString(v) {
						sub := &strEval{pkgs: ev.pkgs, pkg: p, file: fileDeclaring(p, x.Sel.Name)}
						return sub.eval(v, depth+1)
					}
				}
			}
		}
	}
	return markOpen + exprText(e) + markClose, true
}

// isConstString reports an expression made of string literals and names (no call).
func isConstString(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return x.Kind == gotoken.STRING
	case *ast.BinaryExpr:
		return x.Op == gotoken.ADD && isConstString(x.X) && isConstString(x.Y)
	case *ast.ParenExpr:
		return isConstString(x.X)
	case *ast.Ident, *ast.SelectorExpr:
		return true
	}
	return false
}

func fileDeclaring(p *goPackage, name string) *ast.File {
	for _, f := range p.files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for _, n := range vs.Names {
						if n.Name == name {
							return f
						}
					}
				}
			}
		}
	}
	return p.files[0]
}

// exprText returns a short rendering of a Go expression, for the ⟪…⟫ marks.
func exprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprText(x.X) + "." + x.Sel.Name
	case *ast.CallExpr:
		var args []string
		for _, a := range x.Args {
			args = append(args, exprText(a))
		}
		return exprText(x.Fun) + "(" + strings.Join(args, ", ") + ")"
	case *ast.BasicLit:
		return x.Value
	case *ast.IndexExpr:
		return exprText(x.X) + "[" + exprText(x.Index) + "]"
	case *ast.ParenExpr:
		return "(" + exprText(x.X) + ")"
	case *ast.BinaryExpr:
		return exprText(x.X) + " " + x.Op.String() + " " + exprText(x.Y)
	case *ast.UnaryExpr:
		return x.Op.String() + exprText(x.X)
	case *ast.StarExpr:
		return "*" + exprText(x.X)
	}
	return "expr"
}

func TestSQLInventory(t *testing.T) {
	sites := extractSQL(t)
	if len(sites) < 500 {
		t.Fatalf("only %d SQL strings: extraction broken?", len(sites))
	}
	out := os.Getenv("BF_SQL_INVENTORY_OUT")
	if out == "" {
		t.Logf("%d SQL strings (BF_SQL_INVENTORY_OUT to write them)", len(sites))
		return
	}
	var b strings.Builder
	dyn := 0
	for _, s := range sites {
		flag := ""
		if s.Dynamic {
			flag = " [dyn]"
			dyn++
		}
		b.WriteString("## " + s.File + ":" + strconv.Itoa(s.Line) + flag + "\n" + s.SQL + "\n\n")
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{}
	for _, s := range sites {
		files[s.File] = true
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for f := range files {
			if !yield(f) {
				return
			}
		}
	})
	t.Logf("%d SQL strings (%d templates) in %d files", len(sites), dyn, len(names))
}
