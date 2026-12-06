package main

// Completeness of the admin catalogs (docs/web.md "Language of the admin"): every msgid of the
// code and of the templates has a French text in the catalog of its domain or of the shared
// domains (admin, web); no catalog entry is unused; each French text has the fmt verbs of its
// msgid; each domain is named by the rule of domainRule (a module: its template namespace; any
// other package: its path in the repository) and belongs to one package.
//
// The packages walked are found, not listed: every directory of internal/ or cmd/ that holds an
// i18n_fr.json (or internal/web's i18n_admin_fr.json). Its Go files (tests excluded) give the msgids of the
// calls of a Domain value (tr.T, tr.M, tr.N, tr.Errorf, tr.Plural, i18n.Admin.T…), of c.T (the
// package's domain) and of p.Tr (admin); its templates (*.html below it, outside the
// directories of other packages) give the msgids of tr, trs, trParts and trn with literal
// arguments, in the package's domain.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"text/template/parse"

	"bfserver/internal/i18n"
)

// catalogNames are the file names of the French catalogs of the admin.
var catalogNames = []string{"i18n_fr.json", "i18n_admin_fr.json"}

// i18nUse is a msgid found in the code, with where it was found.
type i18nUse struct {
	domain i18n.Domain
	id     string
	at     string
}

// i18nPackage is a directory that holds a catalog.
type i18nPackage struct {
	dir    string
	domain i18n.Domain
}

func TestI18nCatalogs(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var pkgs []*i18nPackage
	// internal/ and cmd/ (cmd/bfserver holds the texts of the Configuration page).
	for _, top := range []string{"internal", "cmd"} {
		err = filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			for _, name := range catalogNames {
				if d.Name() == name {
					pkgs = append(pkgs, &i18nPackage{dir: filepath.Dir(path)})
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(pkgs) < 2 {
		t.Fatalf("%d catalog(s) found under %s", len(pkgs), root)
	}

	catalogs := map[i18n.Domain]map[string]string{} // domain -> msgid -> French text
	var uses []i18nUse
	owners := map[i18n.Domain]string{} // domain -> directory that declares it
	for _, p := range pkgs {
		rel, _ := filepath.Rel(root, p.dir)
		vars, domain, err := goDomain(p.dir)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		p.domain = domain
		if err := domainRule(filepath.ToSlash(rel), p.dir, domain, vars); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
		if other, ok := owners[domain]; ok {
			t.Errorf("%s: domain %q is also the domain of %s", rel, domain, other)
		}
		owners[domain] = rel
		for _, name := range catalogNames {
			data, err := os.ReadFile(filepath.Join(p.dir, name))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			entries, err := readCatalog(data)
			if err != nil {
				t.Errorf("%s/%s: %v", rel, name, err)
				continue
			}
			if catalogs[domain] == nil {
				catalogs[domain] = map[string]string{}
			}
			for k, v := range entries {
				catalogs[domain][k] = v
			}
		}
		goUses, err := goMsgids(root, p.dir, domain, vars)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
		}
		tplUses, err := templateMsgids(root, p.dir, domain)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
		}
		uses = append(append(uses, goUses...), tplUses...)
	}

	t.Logf("%d catalog(s), %d msgid use(s)", len(pkgs), len(uses))

	// Every msgid has a French text.
	used := map[i18n.Domain]map[string]bool{}
	for _, u := range uses {
		found := false
		for _, d := range u.domain.Chain() {
			if _, ok := catalogs[d][u.id]; ok {
				found = true
				if used[d] == nil {
					used[d] = map[string]bool{}
				}
				used[d][u.id] = true
				break
			}
		}
		if !found {
			t.Errorf("%s: %q has no French text in the catalogs of %v", u.at, u.id, u.domain.Chain())
		}
	}
	domains := make([]string, 0, len(catalogs))
	for d := range catalogs {
		domains = append(domains, string(d))
	}
	sort.Strings(domains)
	for _, ds := range domains {
		d := i18n.Domain(ds)
		ids := make([]string, 0, len(catalogs[d]))
		for id := range catalogs[d] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			// No entry unused (a shared entry may also be reached through a module's
			// domain: the lookup above marks the domain where it was found).
			if !used[d][id] && !usedThroughChain(uses, d, id) {
				t.Errorf("catalog %s: %q is used nowhere", d, id)
			}
			// Same fmt verbs.
			if err := sameVerbs(id, catalogs[d][id]); err != nil {
				t.Errorf("catalog %s: %q: %v", d, id, err)
			}
		}
	}

	// The registered catalogs are the files (each package registers its file in its domain).
	for _, ds := range domains {
		d := i18n.Domain(ds)
		reg := i18n.Entries("fr", d)
		for id, text := range catalogs[d] {
			if reg[id] != text {
				t.Errorf("catalog %s: %q is not registered under its domain (got %q)", d, id, reg[id])
			}
		}
	}
}

// usedThroughChain reports whether a msgid of the domain d is used by a domain whose lookup
// reaches d (an entry of admin or web also present in the module's own catalog is still the
// shared vocabulary of the others).
func usedThroughChain(uses []i18nUse, d i18n.Domain, id string) bool {
	for _, u := range uses {
		if u.id != id {
			continue
		}
		for _, c := range u.domain.Chain() {
			if c == d {
				return true
			}
		}
	}
	return false
}

// readCatalog reads a catalog: a flat JSON object of strings, sorted by key, without
// duplicate keys.
func readCatalog(data []byte) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("not a JSON object")
	}
	out := map[string]string{}
	prev := ""
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		var val string
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("%q: %v", key, err)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%q twice", key)
		}
		if len(out) > 0 && key < prev {
			return nil, fmt.Errorf("%q is not sorted (after %q)", key, prev)
		}
		if key == "" || val == "" {
			return nil, fmt.Errorf("empty msgid or text: %q", key)
		}
		out[key], prev = val, key
	}
	return out, nil
}

// goDomain returns the package-level variables of the directory's Go files that hold an
// i18n.Domain (var tr = i18n.Domain("x"), i18n.Admin, i18n.Web), and the package's domain:
// the one they all hold.
func goDomain(dir string) (map[string]i18n.Domain, i18n.Domain, error) {
	files, err := goFiles(dir)
	if err != nil {
		return nil, "", err
	}
	vars := map[string]i18n.Domain{}
	var domain i18n.Domain
	for _, f := range files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || (gd.Tok != token.VAR && gd.Tok != token.CONST) {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, v := range vs.Values {
					d, ok := domainExpr(v, nil)
					if !ok || i >= len(vs.Names) {
						continue
					}
					vars[vs.Names[i].Name] = d
					if domain != "" && domain != d {
						return nil, "", fmt.Errorf("two domains declared: %q and %q", domain, d)
					}
					domain = d
				}
			}
		}
	}
	if domain == "" {
		return nil, "", fmt.Errorf("no domain declared (var tr = i18n.Domain(\"…\"))")
	}
	return vars, domain, nil
}

// domainRule checks the name of a package's domain (docs/web.md "Language of the admin"):
//   - the admin core: internal/webadmin is "admin", internal/web is "web";
//   - a webadmin module (internal/webadmin/<module>): its template namespace, the first argument
//     of its AddPages call, which never holds a "/";
//   - any other package: its path in the repository ("internal/shop", "cmd/bfserver").
//
// A path holds a "/" and a namespace never does: a domain package can never take the domain of
// a module, whatever the modules' namespaces become. A domain renamed after texts were stored
// under it is listed in internal/i18n's legacyDomains, which the stored texts are read through.

func domainRule(rel, dir string, domain i18n.Domain, vars map[string]i18n.Domain) error {
	switch rel {
	case "internal/webadmin":
		if domain != i18n.Admin {
			return fmt.Errorf("the admin core's domain is %q, not %q", i18n.Admin, domain)
		}
		return nil
	case "internal/web":
		if domain != i18n.Web {
			return fmt.Errorf("the layouts' domain is %q, not %q", i18n.Web, domain)
		}
		return nil
	}
	if domain == i18n.Admin || domain == i18n.Web {
		return fmt.Errorf("domain %q belongs to the admin core", domain)
	}
	if mod, ok := strings.CutPrefix(rel, "internal/webadmin/"); ok && !strings.Contains(mod, "/") {
		if strings.Contains(string(domain), "/") {
			return fmt.Errorf("a webadmin module's domain is its template namespace, without \"/\": %q", domain)
		}
		ns, err := pagesNamespace(dir, vars)
		if err != nil {
			return err
		}
		if ns != domain {
			return fmt.Errorf("domain %q differs from the template namespace %q (AddPages)", domain, ns)
		}
		return nil
	}
	if string(domain) != rel {
		return fmt.Errorf("domain %q: a package that is not a webadmin module is named by its path, %q", domain, rel)
	}
	return nil
}

// pagesNamespace returns the namespace a module passes to AddPages (string(tr) or a literal).
func pagesNamespace(dir string, vars map[string]i18n.Domain) (i18n.Domain, error) {
	files, err := goFiles(dir)
	if err != nil {
		return "", err
	}
	var ns []i18n.Domain
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "AddPages" {
				return true
			}
			switch a := call.Args[0].(type) {
			case *ast.BasicLit:
				if s, ok := stringLit(a); ok {
					ns = append(ns, i18n.Domain(s))
				}
			case *ast.CallExpr: // string(tr)
				if id, ok := a.Fun.(*ast.Ident); ok && id.Name == "string" && len(a.Args) == 1 {
					if d, ok := domainExpr(a.Args[0], vars); ok {
						ns = append(ns, d)
					}
				}
			}
			return true
		})
	}
	if len(ns) != 1 {
		return "", fmt.Errorf("%d AddPages call(s) with a namespace read from the code (string(tr) or a literal): want 1", len(ns))
	}
	return ns[0], nil
}

// domainExpr returns the domain an expression stands for: i18n.Domain("x"), i18n.Admin,
// i18n.Web, or a variable of vars.
func domainExpr(e ast.Expr, vars map[string]i18n.Domain) (i18n.Domain, bool) {
	switch x := e.(type) {
	case *ast.Ident:
		d, ok := vars[x.Name]
		return d, ok
	case *ast.SelectorExpr:
		if pkg, ok := x.X.(*ast.Ident); ok && pkg.Name == "i18n" {
			switch x.Sel.Name {
			case "Admin":
				return i18n.Admin, true
			case "Web":
				return i18n.Web, true
			}
		}
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Domain" || len(x.Args) != 1 {
			return "", false
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "i18n" {
			return "", false
		}
		if s, ok := stringLit(x.Args[0]); ok {
			return i18n.Domain(s), true
		}
	}
	return "", false
}

// goFiles parses the Go files of a directory, tests excluded.
func goFiles(dir string) ([]*ast.File, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var out []*ast.File
	fset := token.NewFileSet()
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, m, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// goMsgids returns the msgids of the calls of the directory's Go files.
func goMsgids(root, dir string, pkgDomain i18n.Domain, vars map[string]i18n.Domain) ([]i18nUse, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var out []i18nUse
	fset := token.NewFileSet()
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, m, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			add := func(d i18n.Domain, idx ...int) {
				for _, i := range idx {
					if i >= len(call.Args) {
						continue
					}
					if s, ok := stringLit(call.Args[i]); ok {
						pos := fset.Position(call.Args[i].Pos())
						rel, _ := filepath.Rel(root, pos.Filename)
						out = append(out, i18nUse{domain: d, id: s, at: rel + ":" + strconv.Itoa(pos.Line)})
					}
				}
			}
			if d, ok := domainExpr(sel.X, vars); ok {
				switch sel.Sel.Name {
				case "T":
					add(d, 1)
				case "M", "N", "Errorf":
					add(d, 0)
				case "Plural":
					add(d, 2, 3)
				}
				return true
			}
			switch sel.Sel.Name {
			case "T": // c.T("…"): the domain of the module that owns the route
				add(pkgDomain, 0)
			case "Tr": // p.Tr("…"): the core's domain
				add(i18n.Admin, 0)
			}
			return true
		})
	}
	return out, nil
}

// stringLit returns the value of a string literal.
func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// templateMsgids returns the msgids of the templates below dir (not below the directory of
// another Go package).
func templateMsgids(root, dir string, domain i18n.Domain) ([]i18nUse, error) {
	var out []i18nUse
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir {
				if gos, _ := filepath.Glob(filepath.Join(path, "*.go")); len(gos) > 0 {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".html") {
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		tree := parse.New(rel)
		tree.Mode = parse.SkipFuncCheck | parse.ParseComments
		trees := map[string]*parse.Tree{}
		if _, err := tree.Parse(string(text), "{{", "}}", trees); err != nil {
			return err
		}
		for _, t := range trees {
			walkTemplate(t.Root, func(cmd *parse.CommandNode) {
				ident, ok := cmd.Args[0].(*parse.IdentifierNode)
				if !ok {
					return
				}
				var idx []int
				switch ident.Ident {
				case "tr", "trs", "trParts":
					idx = []int{1}
				case "trn":
					idx = []int{2, 3}
				}
				for _, i := range idx {
					if i < len(cmd.Args) {
						if s, ok := cmd.Args[i].(*parse.StringNode); ok {
							line := 1 + strings.Count(string(text[:min(int(s.Pos), len(text))]), "\n")
							out = append(out, i18nUse{domain: domain, id: s.Text, at: rel + ":" + strconv.Itoa(line)})
						}
					}
				}
			})
		}
		return nil
	})
	return out, err
}

// walkTemplate calls fn on every command of a template tree.
func walkTemplate(n parse.Node, fn func(*parse.CommandNode)) {
	switch x := n.(type) {
	case *parse.ListNode:
		if x == nil {
			return
		}
		for _, c := range x.Nodes {
			walkTemplate(c, fn)
		}
	case *parse.ActionNode:
		walkTemplate(x.Pipe, fn)
	case *parse.PipeNode:
		if x == nil {
			return
		}
		for _, c := range x.Cmds {
			walkTemplate(c, fn)
		}
	case *parse.CommandNode:
		fn(x)
		for _, a := range x.Args {
			walkTemplate(a, fn)
		}
	case *parse.IfNode:
		walkBranch(&x.BranchNode, fn)
	case *parse.RangeNode:
		walkBranch(&x.BranchNode, fn)
	case *parse.WithNode:
		walkBranch(&x.BranchNode, fn)
	case *parse.TemplateNode:
		walkTemplate(x.Pipe, fn)
	}
}

func walkBranch(b *parse.BranchNode, fn func(*parse.CommandNode)) {
	walkTemplate(b.Pipe, fn)
	walkTemplate(b.List, fn)
	walkTemplate(b.ElseList, fn)
}

// sameVerbs checks that a French text formats the same arguments with the same verbs as its
// msgid (in any order, positions given with %[n]). A msgid without verbs is never formatted:
// its text is not checked.
func sameVerbs(id, text string) error {
	want, err := fmtVerbs(i18n.StripContext(id))
	if err != nil || len(want) == 0 { // "100%": a text never formatted
		return nil
	}
	got, err := fmtVerbs(text)
	if err != nil {
		return fmt.Errorf("French text: %v", err)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		return fmt.Errorf("verbs %v in French, %v in the msgid", got, want)
	}
	return nil
}

// fmtVerbs returns the verbs of a format, by argument (index from 1): "%s and %[1]q" gives
// {1: "qs"}. A '*' width or precision counts as a verb of its argument.
func fmtVerbs(s string) (map[int]string, error) {
	out := map[int][]rune{}
	arg := 1
	readIndex := func(i int) (int, error) {
		if i < len(s) && s[i] == '[' {
			j := strings.IndexByte(s[i:], ']')
			if j < 0 {
				return i, fmt.Errorf("unclosed [ in %q", s)
			}
			n, err := strconv.Atoi(s[i+1 : i+j])
			if err != nil || n < 1 {
				return i, fmt.Errorf("bad index in %q", s)
			}
			arg = n
			return i + j + 1, nil
		}
		return i, nil
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		i++
		if i < len(s) && s[i] == '%' {
			continue
		}
		for i < len(s) && strings.IndexByte("+-# 0", s[i]) >= 0 {
			i++
		}
		var err error
		if i, err = readIndex(i); err != nil {
			return nil, err
		}
		if i < len(s) && s[i] == '*' {
			out[arg] = append(out[arg], '*')
			arg++
			i++
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i < len(s) && s[i] == '.' {
			i++
			if i, err = readIndex(i); err != nil {
				return nil, err
			}
			if i < len(s) && s[i] == '*' {
				out[arg] = append(out[arg], '*')
				arg++
				i++
			}
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
		}
		if i, err = readIndex(i); err != nil {
			return nil, err
		}
		if i >= len(s) {
			return nil, fmt.Errorf("%% at the end of %q", s)
		}
		out[arg] = append(out[arg], rune(s[i]))
		arg++
	}
	res := make(map[int]string, len(out))
	for k, v := range out {
		sort.Slice(v, func(a, b int) bool { return v[a] < v[b] })
		res[k] = string(v)
	}
	return res, nil
}

// TestFmtVerbs checks the reading of the verbs of a format.
func TestFmtVerbs(t *testing.T) {
	for _, c := range []struct {
		id, text string
		ok       bool
	}{
		{"Delete %s?", "Supprimer %s ?", true},
		{"%s and %d", "%[2]d puis %[1]s", true},
		{"%d of %s", "%s : %d", false},
		{"%.1f%% done", "%.1f %% fait", true},
		{"%d file(s)", "%d fichier(s) %s", false},
		{"100%", "100 % des joueurs", true},
		{"%5.2f", "%.2f", true},
		{"%v", "%s", false},
	} {
		if err := sameVerbs(c.id, c.text); (err == nil) != c.ok {
			t.Errorf("sameVerbs(%q, %q) = %v", c.id, c.text, err)
		}
	}
}
