package imagegen

// A server of the OpenAI images API on a machine of the operator (batch IG5): vLLM-Omni today
// ("vllm serve <model> --omni", one model per server, "--api-key" for a token); Ollama, LocalAI
// or another once they serve the same routes (Ollama's server refuses image models today).
//
//   - openai-generate: POST <base>/v1/images/generations, JSON {"model", "prompt", "n",
//     "size": "WxH", "response_format": "b64_json", "seed"};
//   - openai-edit: POST <base>/v1/images/edits, multipart: model, prompt, one "image" part per
//     reference (ref-1.png…), n, size, response_format=b64_json, output_format=png, seed;
//   - both answer {"created", "data": [{"b64_json", "url", "revised_prompt"}]}; only b64_json
//     is read (an image address is not fetched); errors {"error": {"message"}}, {"detail"} or
//     {"message"} (400, 422, 503…);
//   - the check: GET <base>/v1/models -> {"data": [{"id"}…]}, the models served.
//
// seed is an extension of vLLM-Omni (random per request); a server that ignores it still draws.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
)

// OpenAI is the provider of the OpenAI-compatible image servers.
type OpenAI struct {
	// Client sends the requests; nil: a client that follows no redirect.
	Client *http.Client
}

// NewOpenAI returns the provider of the OpenAI-compatible image servers.
func NewOpenAI() *OpenAI { return &OpenAI{} }

// Name returns "openai".
func (o *OpenAI) Name() string { return KindOpenAI }

// Label returns the provider's name.
func (o *OpenAI) Label() string { return "OpenAI-compatible" }

// Families returns the OpenAI-compatible families.
func (o *OpenAI) Families() []Family { return append([]Family(nil), openAIFamilies...) }

// CheckKey has nothing to check here (CheckServer asks the server).
func (o *OpenAI) CheckKey(context.Context, string, string) error { return nil }

// Prices: the server lists no price.
func (o *OpenAI) Prices(context.Context, string, []string) (map[string]ListedPrice, error) {
	return map[string]ListedPrice{}, nil
}

// Generate sends one request (generations for the text-only family, edits with the references
// otherwise) and returns the images of the answer.
func (o *OpenAI) Generate(ctx context.Context, _ string, req Request) ([]Image, error) {
	t := req.Target
	if t.BaseURL == "" {
		return nil, tr.Errorf("No server for this job.")
	}
	if !validServedModel(req.Endpoint) {
		return nil, tr.Errorf("Invalid endpoint %s.", req.Endpoint)
	}
	n := max(req.Images, 1)
	size := Size{req.Params.Width, req.Params.Height}.String()
	seed := randomSeed()
	call := localCall{client: o.Client, method: http.MethodPost, token: t.Token, limit: maxLocalImages}
	if req.Family == "openai-generate" {
		body, err := json.Marshal(map[string]any{"model": req.Endpoint, "prompt": req.Prompt, "n": n, "size": size,
			"response_format": "b64_json", "seed": seed})
		if err != nil {
			return nil, err
		}
		call.url, call.ctype, call.body = t.BaseURL+"/v1/images/generations", "application/json", body
	} else {
		if len(req.References) == 0 {
			return nil, tr.Errorf("This model draws from reference images: give at least one.")
		}
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		for _, f := range [][2]string{{"model", req.Endpoint}, {"prompt", req.Prompt}} {
			_ = mw.WriteField(f[0], f[1])
		}
		for i, ref := range req.References {
			if err := formFile(mw, "image", "ref-"+strconv.Itoa(i+1)+".png", "image/png", ref); err != nil {
				return nil, err
			}
		}
		for _, f := range [][2]string{{"n", strconv.Itoa(n)}, {"size", size}, {"response_format", "b64_json"},
			{"output_format", "png"}, {"seed", strconv.FormatInt(seed, 10)}} {
			_ = mw.WriteField(f[0], f[1])
		}
		if err := mw.Close(); err != nil {
			return nil, err
		}
		call.url, call.ctype, call.body = t.BaseURL+"/v1/images/edits", mw.FormDataContentType(), b.Bytes()
	}
	status, data, _, err := call.do(ctx)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, localError(status, data)
	}
	var out struct {
		Data []struct {
			B64 string `json:"b64_json"`
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, tr.Errorf("Unreadable answer from the image server: %v", err)
	}
	if len(out.Data) == 0 {
		return nil, tr.Errorf("The image server returned no image.")
	}
	images := make([]Image, 0, len(out.Data))
	for _, d := range out.Data {
		if d.B64 == "" {
			return nil, tr.Errorf("The image server returned an image address instead of the image itself (b64_json): addresses are not fetched.")
		}
		raw, err := base64.StdEncoding.DecodeString(d.B64)
		if err != nil {
			if raw, err = base64.RawStdEncoding.DecodeString(d.B64); err != nil {
				return nil, tr.Errorf("The image server returned an unreadable image (b64_json).")
			}
		}
		images = append(images, Image{Data: raw, ContentType: "image/png"})
	}
	return images, nil
}

// CheckServer reads the models the server serves and names the enabled models it does not
// serve (free).
func (o *OpenAI) CheckServer(ctx context.Context, t Target, models []ModelTarget) ServerCheck {
	out := ServerCheck{}
	status, data, _, err := localCall{client: o.Client, method: http.MethodGet, url: t.BaseURL + "/v1/models",
		token: t.Token}.do(ctx)
	if err != nil {
		out.Err = err
		return out
	}
	if status != http.StatusOK {
		out.Err = localError(status, data)
		return out
	}
	var v struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		out.Err = tr.Errorf("Unreadable answer from the image server: %v", err)
		return out
	}
	out.OK = true
	for _, d := range v.Data {
		if d.ID != "" && !slices.Contains(out.Served, d.ID) {
			out.Served = append(out.Served, d.ID)
		}
	}
	for _, m := range models {
		if !slices.Contains(out.Served, m.Model.Endpoint) && !slices.Contains(out.NotServed, m.Model.Endpoint) {
			out.NotServed = append(out.NotServed, m.Model.Endpoint)
		}
	}
	return out
}
