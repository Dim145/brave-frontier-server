package imagegen

// Local image servers (batch IG5, docs/web/imagegen.md § "Local servers"): image models run on
// the operator's own machines instead of a paid provider. Two kinds of server:
//
//   - comfyui: a ComfyUI that runs a workflow stored in the settings (comfyui.go, workflows.go);
//   - openai: a server of the OpenAI images API, /v1/images/generations and /v1/images/edits
//     (openai.go): vLLM-Omni today; Ollama or LocalAI once they serve those routes.
//
// A server is a row of the settings: its address, an optional token (sent as "Authorization:
// Bearer", a secret written by the owner and never shown back), the time a job may take, on or
// off. A model of a local family names its server; its price defaults to 0 (free: an estimate
// of the electricity can be set), and a job estimated at 0 is never refused by the monthly cap.
// Private and LAN addresses are allowed (that is the point); the settings stay owner-only, in
// sensitive mode.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Kinds of local server: also the names of their providers.
const (
	KindComfyUI = "comfyui"
	KindOpenAI  = "openai"
)

// ServerKinds lists the kinds of local server, in the order of the form.
var ServerKinds = []string{KindComfyUI, KindOpenAI}

// IsLocal reports whether a provider runs on a server of the operator.
func IsLocal(provider string) bool { return provider == KindComfyUI || provider == KindOpenAI }

// Server is a local image server of the settings.
type Server struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	// URL is the base address: scheme, host, port, and a path prefix behind a reverse proxy;
	// without a trailing slash (nor /v1 for an OpenAI-compatible server: the routes add it).
	URL string `json:"url"`
	// Token is sent as "Authorization: Bearer <token>" when set (vLLM's --api-key, a reverse
	// proxy in front of a ComfyUI): a secret, never shown back nor logged.
	Token          string `json:"token,omitempty"`
	TimeoutMinutes int    `json:"timeout_minutes"`
	Enabled        bool   `json:"enabled"`
}

// Timeout returns the bound of a job on the server.
func (s Server) Timeout() time.Duration {
	if s.TimeoutMinutes < 1 {
		return time.Duration(DefaultServerTimeout) * time.Minute
	}
	return time.Duration(s.TimeoutMinutes) * time.Minute
}

// Limits of the servers.
const (
	MaxServers           = 6
	DefaultServerTimeout = 10
	MaxServerTimeout     = 60
	maxServerURL         = 300
	maxTokenLen          = 512
)

// Target is where a local job goes: its server's address, token and bound, read from the
// settings when the job runs, and for ComfyUI the workflow. fal ignores it.
type Target struct {
	Server   string
	BaseURL  string
	Token    string
	Timeout  time.Duration
	Workflow *Workflow
}

// String describes the target without its token.
func (t Target) String() string { return t.Server + " " + t.BaseURL }

// localSizes are the sizes offered by the local families (pixels; 1280 × 1024 is the game's
// 5:4).
var localSizes = []Size{{1024, 1024}, {1280, 1024}, {1024, 1280}, {1152, 896}, {896, 1152}, {1344, 768}, {768, 1344},
	{1536, 1536}, {1600, 1280}, {1280, 1600}}

var localSize = Size{1280, 1024}

// comfyFamilies and openAIFamilies are the request schemas of the local servers. Their price is
// 0 (the owner can set an estimate); their endpoint is a workflow id (ComfyUI) or the name of
// the model the server serves (OpenAI-compatible), typed in the settings.
var (
	comfyFamilies = []Family{
		{ID: "comfyui", Provider: KindComfyUI, Op: OpGenerate, Label: "ComfyUI workflow", Text: tr.N("ComfyUI workflow"),
			Caps: Capabilities{MaxReferences: maxWorkflowImages, MaxImages: 4, Sizes: localSizes, Size: localSize}},
		{ID: "comfyui-cutout", Provider: KindComfyUI, Op: OpCutout, Label: "ComfyUI workflow (background removal)",
			Text: tr.N("ComfyUI workflow (background removal)"),
			Caps: Capabilities{MinReferences: 1, MaxReferences: 1, MaxImages: 1}},
	}
	openAIFamilies = []Family{
		{ID: "openai-edit", Provider: KindOpenAI, Op: OpGenerate, Label: "OpenAI-compatible images API, edits",
			Text: tr.N("OpenAI-compatible images API, from references (edits)"),
			Caps: Capabilities{MinReferences: 1, MaxReferences: 4, MaxImages: 4, Sizes: localSizes, Size: localSize}},
		{ID: "openai-generate", Provider: KindOpenAI, Op: OpGenerate, Label: "OpenAI-compatible images API, text only",
			Text: tr.N("OpenAI-compatible images API, from the text only (generations)"),
			Caps: Capabilities{MaxImages: 4, Sizes: localSizes, Size: localSize}},
	}
)

// serverIDRe is a server id, like a model id.
var serverIDRe = modelIDRe

// NormalizeServerURL checks the address of a server of kind and returns it without its
// trailing slash (and /v1 for an OpenAI-compatible server): http or https, a host, no user,
// query nor fragment; a path prefix is kept (a reverse proxy).
func NormalizeServerURL(kind, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxServerURL || strings.ContainsAny(raw, "#?\\ \t\r\n") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", false
		}
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if kind == KindOpenAI {
		path = strings.TrimRight(strings.TrimSuffix(path, "/v1"), "/")
	}
	return u.Scheme + "://" + u.Host + path, true
}

// validToken reports whether a token is 1 to 512 printable characters without spaces.
func validToken(t string) bool {
	if t == "" || len(t) > maxTokenLen || !utf8.ValidString(t) {
		return false
	}
	for _, r := range t {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// validServedModel reports whether s can be the name of a model an OpenAI-compatible server
// serves ("Qwen/Qwen-Image-Edit-2511", "z-image-turbo"): 1 to 200 printable characters,
// without spaces.
func validServedModel(s string) bool {
	if n := utf8.RuneCountInString(s); n < 1 || n > 200 || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// ---- HTTP to a local server -------------------------------------------------------------------

// Limits of the answers of a local server.
const (
	maxLocalAnswer = 4 << 20   // a JSON answer (prompt, history, models, node info)
	maxLocalImages = 128 << 20 // an OpenAI-compatible answer: its images in base64
	maxLocalImage  = 48 << 20  // an image of ComfyUI (/view)
	maxLocalError  = 64 << 10  // an error body, read for its detail
	// cancelTimeout bounds the best-effort stop of a run whose job ended (timeout, shutdown).
	cancelTimeout = 5 * time.Second
)

// localHTTP sends the requests to the local servers: a redirect is not followed (its answer is
// an error), the context of each call bounds it, and no proxy of the environment
// (HTTP_PROXY, HTTPS_PROXY) is used: the address is on the operator's network.
var localHTTP = &http.Client{Transport: localTransport(),
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// localTransport returns the default transport without its proxy.
func localTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}

// localCall is a request to a local server.
type localCall struct {
	client *http.Client
	method string
	url    string
	token  string
	ctype  string
	body   []byte
	// limit bounds the answer of a 200 (maxLocalAnswer when 0).
	limit int64
}

// do sends the request and returns the status, the body (bounded: limit for a 200,
// maxLocalError otherwise) and the Content-Type of the answer. The token goes in a header,
// never in an error.
func (c localCall) do(ctx context.Context) (int, []byte, string, error) {
	var body io.Reader
	if c.body != nil {
		body = bytes.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(ctx, c.method, c.url, body)
	if err != nil {
		return 0, nil, "", tr.Errorf("Invalid address of the image server: %v", err)
	}
	if c.ctype != "" {
		req.Header.Set("Content-Type", c.ctype)
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := c.client
	if client == nil {
		client = localHTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, "", localTransportError(ctx, err)
	}
	defer resp.Body.Close()
	limit := c.limit
	if limit <= 0 {
		limit = maxLocalAnswer
	}
	if resp.StatusCode != http.StatusOK {
		limit = maxLocalError
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, "", localTransportError(ctx, err)
	}
	if int64(len(data)) > limit {
		if resp.StatusCode != http.StatusOK {
			data = data[:limit]
		} else {
			return 0, nil, "", tr.Errorf("The answer of the image server is too large.")
		}
	}
	return resp.StatusCode, data, resp.Header.Get("Content-Type"), nil
}

// localTransportError returns the error of a request that got no answer: the context's own
// error when it ended (deadline, shutdown), otherwise "could not be reached" (an
// unreachableError).
func localTransportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return unreachableError{tr.Errorf("The image server could not be reached: %v", err)}
}

// unreachableError is a request that got no answer (connection refused or reset): a poll can
// try again.
type unreachableError struct{ err error }

func (e unreachableError) Error() string { return e.err.Error() }
func (e unreachableError) Unwrap() error { return e.err }

// localError returns the error of a non-200 answer of a local server.
func localError(status int, body []byte) *ProviderError {
	detail := errorDetail(body)
	if detail == "" {
		detail = http.StatusText(status)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return &ProviderError{Status: status, Msg: tr.M("The image server rejected the token (HTTP %d): %s", status, detail)}
	}
	if status >= 300 && status < 400 {
		return &ProviderError{Status: status, Msg: tr.M("The image server answered with a redirect (HTTP %d): check its address in the settings.", status)}
	}
	return &ProviderError{Status: status, Msg: tr.M("The image server refused the request (HTTP %d): %s", status, detail)}
}

// formFile adds a file part with its own Content-Type.
func formFile(mw *multipart.Writer, field, name, ctype string, data []byte) error {
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="`+field+`"; filename="`+name+`"`)
	h.Set("Content-Type", ctype)
	w, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// randomSeed returns a random seed below 2^48 (what the samplers accept everywhere).
func randomSeed() int64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return int64(binary.BigEndian.Uint64(b[:]) & (1<<48 - 1))
}

// newPromptID returns a random UUID (version 4), the id of a ComfyUI run.
func newPromptID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// clip returns text on one line, at most 300 characters.
func clip(text string) string {
	text = strings.Join(strings.Fields(strings.ToValidUTF8(text, "?")), " ")
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300]) + "…"
	}
	return text
}

// ---- Server check ---------------------------------------------------------------------------

// ModelTarget is a model to check on its server, with its workflow (ComfyUI).
type ModelTarget struct {
	Model    Model
	Workflow *Workflow
}

// ServerCheck is the result of the check of a local server.
type ServerCheck struct {
	// Server is the server checked, without its token.
	Server Server
	// OK: the server answered.
	OK bool
	// Version: ComfyUI's version.
	Version string
	// Served: the models an OpenAI-compatible server serves; NotServed: the enabled models'
	// names it does not serve.
	Served, NotServed []string
	// Missing: ComfyUI node types a workflow of an enabled model uses and the server does not
	// know ("<workflow>: <class_type>", a custom node not installed); NoWorkflow: the workflow
	// ids of enabled models that are not stored.
	Missing, NoWorkflow []string
	Err                 error
}

// ServerChecker is a provider that runs on the operator's servers: its check asks the server
// itself, at no cost.
type ServerChecker interface {
	CheckServer(ctx context.Context, t Target, models []ModelTarget) ServerCheck
}
