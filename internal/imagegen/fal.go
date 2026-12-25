package imagegen

// fal.ai (https://fal.ai), the first provider: one synchronous call per job.
//
//   - Generate: POST https://fal.run/<endpoint>, "Authorization: Key <key>", JSON body of the
//     family with "sync_mode": true (the images come back in the answer, as data URIs; an https
//     URL is fetched too). Privacy: "X-Fal-Store-IO: 0" (fal keeps neither the request nor the
//     answer in its history) and "X-Fal-Object-Lifecycle-Preference" (a file fal had to store
//     anyway expires after an hour).
//   - CheckKey: GET https://api.fal.ai/v1/models?endpoint_id=<endpoint>, which costs nothing.
//     fal checks the key first: 401 for a rejected key, 404 for an accepted key and an unknown
//     endpoint (checked on 2026-12-20).
//   - Prices: GET https://api.fal.ai/v1/models/pricing?endpoint_id=<endpoint>, free too.
//   - Background removal (family bria-rmbg, batches IG3 and IG6): the same POST, body
//     {"image_url": <data URI>, "sync_mode": true}, answer {"image": {"url": …}} (one image,
//     RGBA, the size of the input; schema and price read on 2026-12-20: $0.018 a call).

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"bfserver/internal/i18n"
)

// fal's addresses.
const (
	FalRunURL = "https://fal.run"
	FalAPIURL = "https://api.fal.ai"
)

// FalLifecycle is the value of X-Fal-Object-Lifecycle-Preference: an hour.
const FalLifecycle = `{"expiration_duration_seconds": 3600}`

// Limits of fal's answers.
const (
	maxFalAnswer = 400 << 20 // a JSON answer (four 4K PNG in base64)
	maxFalImage  = 96 << 20  // an image fetched from a URL
	maxFalError  = 64 << 10  // an error body, read for its detail
)

// falFamilies are the request schemas of fal known to the server (checked against the OpenAPI
// schemas of the endpoints on 2026-12-16 and 2026-12-20).
var falFamilies = []Family{
	{ID: "nano-banana-pro", Provider: "fal", Op: OpGenerate, Label: "Gemini 3 Pro Image (Nano Banana Pro)",
		Endpoint: "fal-ai/nano-banana-pro/edit", Price: 150_000, PriceListed: true,
		Caps: Capabilities{MinReferences: 1, MaxReferences: 14, MaxImages: 4,
			Aspects:     []string{"21:9", "16:9", "3:2", "4:3", "5:4", "1:1", "4:5", "3:4", "2:3", "9:16"},
			Resolutions: []string{"1K", "2K", "4K"}, Aspect: "5:4", Resolution: "2K", DoubleAt: "4K"}},
	{ID: "gpt-image", Provider: "fal", Op: OpGenerate, Label: "GPT Image 2.6",
		Endpoint: "openai/gpt-image-2.6/flare/edit", Price: 100_000, // measured: $0.05 to $0.09 an image
		Caps: Capabilities{MinReferences: 1, MaxReferences: 16, MaxImages: 4, Transparency: true, Reasoning: true,
			Sizes: []Size{{2048, 1664}, {1664, 2048}, {2048, 2048}, {2048, 1536}, {1536, 2048}, {2048, 1360}, {2304, 1280}, {2048, 1024}, {1024, 1024}},
			Size:  Size{2048, 1664}}},
	{ID: "flux-klein", Provider: "fal", Op: OpGenerate, Label: "FLUX.3 Klein",
		Endpoint: "blackforestlabs/flux-3/klein/edit-image", Price: 20_000,
		Caps: Capabilities{MinReferences: 1, MaxReferences: 10, MaxImages: 4,
			Sizes: []Size{{1600, 1280}, {1280, 1600}, {1536, 1536}, {2048, 1536}, {1536, 2048}, {1024, 1024}},
			Size:  Size{1600, 1280}}},
	{ID: "bria-rmbg", Provider: "fal", Op: OpCutout, Label: "Bria RMBG 2.0",
		Endpoint: "fal-ai/bria/background/remove", Price: 18_000, PriceListed: true,
		Caps: Capabilities{MinReferences: 1, MaxReferences: 1, MaxImages: 1}},
}

// endpointRe is a fal endpoint id: "owner/model[/path…]".
var endpointRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}(/[A-Za-z0-9][A-Za-z0-9._-]{0,63}){1,5}$`)

// ValidEndpoint reports whether s is an endpoint id such as fal-ai/nano-banana-pro/edit.
func ValidEndpoint(s string) bool { return endpointRe.MatchString(s) }

// Fal is the fal.ai provider.
type Fal struct {
	// RunURL and APIURL: fal's addresses (FalRunURL, FalAPIURL); a test sets its own.
	RunURL, APIURL string
	// Client sends the requests; nil: http.DefaultClient. The context of each call bounds it.
	Client *http.Client
}

// NewFal returns the fal provider with its real addresses.
func NewFal() *Fal { return &Fal{RunURL: FalRunURL, APIURL: FalAPIURL} }

// Name returns "fal".
func (f *Fal) Name() string { return "fal" }

// Label returns "fal.ai".
func (f *Fal) Label() string { return "fal.ai" }

// Families returns fal's request schemas.
func (f *Fal) Families() []Family { return append([]Family(nil), falFamilies...) }

func (f *Fal) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return http.DefaultClient
}

// ProviderError is an error answered by the provider (an HTTP status and its detail): it drew
// nothing, so nothing is billed.
type ProviderError struct {
	Status int
	Msg    i18n.Msg
	// KeyAccepted: the key was accepted, the endpoint is unknown (CheckKey).
	KeyAccepted bool
}

func (e *ProviderError) Error() string { return e.Msg.String() }

// Unwrap returns the message as an *i18n.Error (i18n.Localize).
func (e *ProviderError) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

// IsNotBilled reports whether err is an answer of the provider that drew nothing.
func IsNotBilled(err error) bool {
	var pe *ProviderError
	return errors.As(err, &pe)
}

// falError returns the error of a non-200 answer of fal.
func falError(status int, body []byte) *ProviderError {
	detail := errorDetail(body)
	if detail == "" {
		detail = http.StatusText(status)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return &ProviderError{Status: status, Msg: tr.M("fal rejected the API key (HTTP %d): %s", status, detail)}
	}
	return &ProviderError{Status: status, Msg: tr.M("fal refused the request (HTTP %d): %s", status, detail)}
}

// errorDetail returns the readable part of an error body of fal: {"detail": "…"}, {"detail":
// [{"loc": [...], "msg": "…"}]}, {"error": {"message": "…"}} or {"message": "…"}; otherwise
// the start of the body. At most 300 characters.
func errorDetail(body []byte) string {
	var v struct {
		Detail  json.RawMessage `json:"detail"`
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	text := ""
	if json.Unmarshal(body, &v) == nil {
		var s string
		var list []struct {
			Loc []any  `json:"loc"`
			Msg string `json:"msg"`
		}
		var obj struct {
			Message string `json:"message"`
		}
		switch {
		case len(v.Detail) > 0 && json.Unmarshal(v.Detail, &s) == nil:
			text = s
		case len(v.Detail) > 0 && json.Unmarshal(v.Detail, &list) == nil && len(list) > 0:
			var parts []string
			for _, d := range list {
				var loc []string
				for _, l := range d.Loc {
					if ls, ok := l.(string); ok && ls != "body" {
						loc = append(loc, ls)
					}
				}
				if len(loc) > 0 {
					parts = append(parts, strings.Join(loc, ".")+": "+d.Msg)
				} else {
					parts = append(parts, d.Msg)
				}
			}
			text = strings.Join(parts, "; ")
		case len(v.Error) > 0 && json.Unmarshal(v.Error, &obj) == nil && obj.Message != "":
			text = obj.Message
		case len(v.Error) > 0 && json.Unmarshal(v.Error, &s) == nil:
			text = s
		case v.Message != "":
			text = v.Message
		}
	}
	if text == "" {
		text = string(body)
	}
	text = strings.Join(strings.Fields(strings.ToValidUTF8(text, "?")), " ")
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300]) + "…"
	}
	return text
}

// body returns the JSON body of a request, by family.
func (f *Fal) body(req Request) (map[string]any, error) {
	refs := make([]string, len(req.References))
	for i, r := range req.References {
		refs[i] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(r)
	}
	if req.Family == "bria-rmbg" { // one image, no text
		if len(refs) != 1 {
			return nil, tr.Errorf("A background removal takes one image.")
		}
		return map[string]any{"image_url": refs[0], "sync_mode": true}, nil
	}
	b := map[string]any{"prompt": req.Prompt, "image_urls": refs, "num_images": req.Images,
		"output_format": "png", "sync_mode": true}
	p := req.Params
	switch req.Family {
	case "nano-banana-pro":
		b["aspect_ratio"], b["resolution"] = p.Aspect, p.Resolution
	case "gpt-image":
		b["image_size"] = map[string]int{"width": p.Width, "height": p.Height}
		b["quality"] = "high"
		b["background"] = "opaque"
		if p.Transparent {
			b["background"] = "transparent"
		}
		if p.Reasoning != "" {
			b["reasoning_effort"] = p.Reasoning
		}
	case "flux-klein":
		b["image_size"] = map[string]int{"width": p.Width, "height": p.Height}
	default:
		return nil, tr.Errorf("Unknown model family %s.", req.Family)
	}
	return b, nil
}

// Generate calls the endpoint once and returns the images.
func (f *Fal) Generate(ctx context.Context, key string, req Request) ([]Image, error) {
	if !ValidEndpoint(req.Endpoint) {
		return nil, tr.Errorf("Invalid endpoint %s.", req.Endpoint)
	}
	body, err := f.body(req)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(f.RunURL, "/")+"/"+req.Endpoint,
		bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Authorization", "Key "+key)
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "application/json")
	hreq.Header.Set("X-Fal-Store-IO", "0")
	hreq.Header.Set("X-Fal-Object-Lifecycle-Preference", FalLifecycle)
	resp, err := f.client().Do(hreq)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxFalError))
		return nil, falError(resp.StatusCode, raw)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFalAnswer+1))
	if err != nil {
		return nil, transportError(ctx, err)
	}
	if len(raw) > maxFalAnswer {
		return nil, tr.Errorf("The answer of fal is too large.")
	}
	type falImage struct {
		URL         string `json:"url"`
		ContentType string `json:"content_type"`
	}
	var out struct {
		Images []falImage `json:"images"`
		Image  *falImage  `json:"image"` // a background removal: one image
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, tr.Errorf("Unreadable answer from fal: %v", err)
	}
	if len(out.Images) == 0 && out.Image != nil && out.Image.URL != "" {
		out.Images = append(out.Images, *out.Image)
	}
	if len(out.Images) == 0 {
		return nil, tr.Errorf("fal returned no image.")
	}
	images := make([]Image, 0, len(out.Images))
	for _, im := range out.Images {
		img, err := f.fetch(ctx, im.URL, im.ContentType)
		if err != nil {
			return nil, err
		}
		images = append(images, img)
	}
	return images, nil
}

// fetch returns the image of a result: a data URI, or an https URL fetched without the key.
func (f *Fal) fetch(ctx context.Context, ref, ctype string) (Image, error) {
	if strings.HasPrefix(ref, "data:") {
		return parseDataURI(ref)
	}
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return Image{}, tr.Errorf("fal returned an image address that is neither a data URI nor https.")
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Image{}, err
	}
	resp, err := f.client().Do(hreq)
	if err != nil {
		return Image{}, transportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Image{}, tr.Errorf("The image returned by fal could not be fetched (HTTP %d).", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFalImage+1))
	if err != nil {
		return Image{}, transportError(ctx, err)
	}
	if len(data) > maxFalImage {
		return Image{}, tr.Errorf("The image returned by fal is too large.")
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		ctype = ct
	}
	return Image{Data: data, ContentType: ctype}, nil
}

// parseDataURI decodes "data:image/png;base64,…".
func parseDataURI(s string) (Image, error) {
	head, payload, ok := strings.Cut(strings.TrimPrefix(s, "data:"), ",")
	if !ok || !strings.HasSuffix(head, ";base64") {
		return Image{}, tr.Errorf("fal returned an unreadable data URI.")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(payload); err != nil {
			return Image{}, tr.Errorf("fal returned an unreadable data URI.")
		}
	}
	return Image{Data: data, ContentType: strings.TrimSuffix(head, ";base64")}, nil
}

// transportError returns the error of a request that got no answer: the context's own error
// when it ended (deadline, shutdown), otherwise "could not be reached".
func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return tr.Errorf("fal could not be reached: %v", err)
}

// apiGet sends a GET to fal's platform API with the key and returns the status and the body.
func (f *Fal) apiGet(ctx context.Context, key, path string, query url.Values) (int, []byte, error) {
	u := strings.TrimRight(f.APIURL, "/") + path + "?" + query.Encode()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	hreq.Header.Set("Authorization", "Key "+key)
	hreq.Header.Set("Accept", "application/json")
	resp, err := f.client().Do(hreq)
	if err != nil {
		return 0, nil, transportError(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, transportError(ctx, err)
	}
	return resp.StatusCode, body, nil
}

// CheckKey asks fal's model list about endpoint with the key: nil if accepted; a
// *ProviderError with KeyAccepted when the key is good and the endpoint unknown.
func (f *Fal) CheckKey(ctx context.Context, key, endpoint string) error {
	if !ValidEndpoint(endpoint) {
		return tr.Errorf("Invalid endpoint %s.", endpoint)
	}
	status, body, err := f.apiGet(ctx, key, "/v1/models", url.Values{"endpoint_id": {endpoint}})
	switch {
	case err != nil:
		return err
	case status == http.StatusOK:
		return nil
	case status == http.StatusNotFound:
		return &ProviderError{Status: status, KeyAccepted: true,
			Msg: tr.M("The key is accepted, but fal does not know the endpoint %s.", endpoint)}
	}
	return falError(status, body)
}

// Prices returns fal's listed price of each endpoint (one free request per endpoint; an
// unknown endpoint is left out).
func (f *Fal) Prices(ctx context.Context, key string, endpoints []string) (map[string]ListedPrice, error) {
	out := map[string]ListedPrice{}
	for _, ep := range endpoints {
		if !ValidEndpoint(ep) {
			continue
		}
		if _, done := out[ep]; done {
			continue
		}
		status, body, err := f.apiGet(ctx, key, "/v1/models/pricing", url.Values{"endpoint_id": {ep}})
		if err != nil {
			return out, err
		}
		if status == http.StatusNotFound {
			continue
		}
		if status != http.StatusOK {
			return out, falError(status, body)
		}
		var v struct {
			Prices []struct {
				EndpointID string  `json:"endpoint_id"`
				UnitPrice  float64 `json:"unit_price"`
				Unit       string  `json:"unit"`
				Currency   string  `json:"currency"`
			} `json:"prices"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return out, tr.Errorf("Unreadable answer from fal: %v", err)
		}
		for _, p := range v.Prices {
			out[p.EndpointID] = ListedPrice{UnitPrice: p.UnitPrice, Unit: p.Unit, Currency: p.Currency}
		}
	}
	return out, nil
}

// CheckTimeout bounds a key check or a price lookup.
const CheckTimeout = 20 * time.Second
