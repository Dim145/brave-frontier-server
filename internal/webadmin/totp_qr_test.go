package webadmin

import (
	"encoding/xml"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/boombuler/barcode/qr"

	"bfserver/internal/adminauth"
)

var (
	qrSVGRe   = regexp.MustCompile(`(?s)<svg [^>]*id="qr-totp".*?</svg>`)
	totpURIRe = regexp.MustCompile(`id="uri-totp" class="mono">([^<]+)<`)
	qrRunRe   = regexp.MustCompile(`M(\d+) (\d+)h(\d+)v1h-(\d+)z`)
)

// qrModules reads back the dark modules of a path written by newQRCode, quiet zone included.
func qrModules(t *testing.T, path string, side int) [][]bool {
	t.Helper()
	if rest := qrRunRe.ReplaceAllString(path, ""); rest != "" || path == "" {
		t.Fatalf("path data not made of runs: %q", rest)
	}
	grid := make([][]bool, side)
	for i := range grid {
		grid[i] = make([]bool, side)
	}
	for _, m := range qrRunRe.FindAllStringSubmatch(path, -1) {
		x, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		n, _ := strconv.Atoi(m[3])
		back, _ := strconv.Atoi(m[4])
		if n == 0 || n != back || x+n > side || y >= side {
			t.Fatalf("run %q outside the %d×%d square", m[0], side, side)
		}
		for i := x; i < x+n; i++ {
			if grid[y][i] {
				t.Fatalf("module (%d, %d) drawn twice", i, y)
			}
			grid[y][i] = true
		}
	}
	return grid
}

// checkQRModules compares the drawn modules with the encoder's code of text, and checks the
// fixed patterns of any QR code on their own: three finder patterns in the top-left,
// top-right and bottom-left corners and the timing lines between them, after a quiet zone of
// four light modules. A mirrored, rotated or shifted drawing fails.
func checkQRModules(t *testing.T, text string, side int, path string) {
	t.Helper()
	ref, err := qr.Encode(text, qr.M, qr.Auto)
	if err != nil {
		t.Fatal(err)
	}
	n := ref.Bounds().Dx()
	if side != n+2*qrQuietZone || (n-17)%4 != 0 || n < 21 {
		t.Fatalf("side %d for a code of %d modules", side, n)
	}
	grid := qrModules(t, path, side)
	dark := func(x, y int) bool { return grid[y+qrQuietZone][x+qrQuietZone] }
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			if want := qrDark(ref, x-qrQuietZone, y-qrQuietZone); grid[y][x] != want {
				t.Fatalf("module (%d, %d): %v, the encoder says %v", x, y, grid[y][x], want)
			}
		}
	}
	for _, c := range [][2]int{{0, 0}, {n - 7, 0}, {0, n - 7}} {
		for dy := 0; dy < 7; dy++ {
			for dx := 0; dx < 7; dx++ {
				ring := max(qrAbs(dx-3), qrAbs(dy-3)) // 3: dark border, 2: light ring, 0-1: dark centre
				if dark(c[0]+dx, c[1]+dy) != (ring != 2) {
					t.Fatalf("finder pattern at (%d, %d): module (%d, %d) wrong", c[0], c[1], dx, dy)
				}
			}
		}
	}
	for i := 8; i < n-8; i++ {
		if dark(i, 6) != (i%2 == 0) || dark(6, i) != (i%2 == 0) {
			t.Fatalf("timing pattern broken at %d", i)
		}
	}
}

func qrAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestQRCodeModules(t *testing.T) {
	for _, login := range []string{"admin", "a-rather.long_login-of-32-chars"} {
		uri := adminauth.TOTPURI(totpIssuer, login, "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
		code, ok := newQRCode(uri)
		if !ok {
			t.Fatalf("%s: no QR code", uri)
		}
		checkQRModules(t, uri, code.Side, code.Path)
		t.Logf("%s: %d modules a side, quiet zone included", login, code.Side)
	}
	// Too long for a QR code: none (the page keeps the key and the address).
	if code, ok := newQRCode(strings.Repeat("x", 3000)); ok || code != nil {
		t.Error("QR code for 3,000 bytes")
	}
}

// The activation page shows the QR code of the otpauth:// address it prints, as inline SVG
// with a text alternative; the key stays written under it. Neither is shown outside the
// sensitive mode (nor after the confirmation: enrollHTTP).
func TestTwoFactorQRCode(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	if r := b.post("/two-factor", "/two-factor/activate", nil); r.code != http.StatusSeeOther {
		t.Fatalf("enrollment: %d", r.code)
	}
	page := b.get("/two-factor")
	svg := qrSVGRe.FindString(page.body)
	um := totpURIRe.FindStringSubmatch(page.body)
	km := totpKeyRe.FindStringSubmatch(page.body)
	if page.code != http.StatusOK || svg == "" || um == nil || km == nil {
		t.Fatalf("QR code, address or key missing (%d)\n%s", page.code, page.body)
	}
	if strings.Index(page.body, svg) > strings.Index(page.body, `id="key-totp"`) {
		t.Error("the key is not written under the QR code")
	}
	uri := html.UnescapeString(um[1])
	secret := strings.ReplaceAll(km[1], " ", "")
	if u, err := url.Parse(uri); err != nil || u.Scheme != "otpauth" || u.Query().Get("secret") != secret {
		t.Fatalf("address %q does not hold the key %s", uri, secret)
	}

	// Well-formed SVG, with its text alternative, and nothing the CSP refuses.
	var doc struct {
		ViewBox  string `xml:"viewBox,attr"`
		Role     string `xml:"role,attr"`
		Labelled string `xml:"aria-labelledby,attr"`
		Title    struct {
			ID   string `xml:"id,attr"`
			Text string `xml:",chardata"`
		} `xml:"title"`
		Path struct {
			D string `xml:"d,attr"`
		} `xml:"path"`
	}
	if err := xml.Unmarshal([]byte(svg), &doc); err != nil {
		t.Fatalf("SVG not well-formed: %v\n%s", err, svg)
	}
	if doc.Role != "img" || doc.Labelled == "" || doc.Labelled != doc.Title.ID || strings.TrimSpace(doc.Title.Text) == "" {
		t.Errorf("no text alternative: role %q, labelled by %q, title %q %q", doc.Role, doc.Labelled, doc.Title.ID, doc.Title.Text)
	}
	if strings.Contains(svg, "style") || strings.Contains(svg, "<script") || strings.Contains(svg, "href") {
		t.Error("the SVG holds a style, a script or a link")
	}
	f := strings.Fields(doc.ViewBox)
	side, err := strconv.Atoi(f[len(f)-1])
	if len(f) != 4 || f[0] != "0" || f[1] != "0" || f[2] != f[3] || err != nil {
		t.Fatalf("viewBox %q", doc.ViewBox)
	}
	// The modules drawn are those of the address printed on the page.
	checkQRModules(t, uri, side, doc.Path.D)

	// Outside the sensitive mode, neither the key nor its QR code.
	e.clock.add(11 * time.Minute)
	if r := b.get("/two-factor"); strings.Contains(r.body, `id="qr-totp"`) || strings.Contains(r.body, km[1]) {
		t.Error("QR code shown outside the sensitive mode")
	}
}
