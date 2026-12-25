package imagegen

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
)

// Provider is a service that draws images from a text and reference images. fal.ai is the
// first (fal.go); the operator's own servers follow (batch IG5): a ComfyUI (comfyui.go) and a
// server of the OpenAI images API (openai.go).
type Provider interface {
	// Name is the provider's id ("fal", "comfyui", "openai"), stored with each model and each
	// job.
	Name() string
	// Label is the provider's name, as the page shows it.
	Label() string
	// Families returns the request schemas the provider knows.
	Families() []Family
	// Generate sends one request with the key (fal; "" for a local server, whose address and
	// token are req.Target) and returns the images, in the order of the answer. An error that
	// the provider answered (it drew nothing) satisfies IsNotBilled.
	Generate(ctx context.Context, key string, req Request) ([]Image, error)
	// CheckKey asks the provider, at no cost, whether key is accepted; endpoint names the model
	// the check is about (the default model).
	CheckKey(ctx context.Context, key, endpoint string) error
	// Prices returns the provider's listed price of each endpoint, at no cost (an endpoint
	// missing from the answer: unknown).
	Prices(ctx context.Context, key string, endpoints []string) (map[string]ListedPrice, error)
}

// ListedPrice is the price a provider lists for an endpoint: unit price, unit (images,
// megapixels, "units"…) and currency.
type ListedPrice struct {
	UnitPrice float64
	Unit      string
	Currency  string
}

// Operations of a family (and of a job).
const (
	// OpGenerate draws images from a text and reference images.
	OpGenerate = "generate"
	// OpCutout removes the background of one image (no text, one image back; batches IG3 and
	// IG6: the game's artworks are transparent PNG, Gemini draws opaque ones).
	OpCutout = "cutout"
)

// Family is a request schema: how a model of this family is called, and what it can do.
type Family struct {
	ID       string
	Provider string
	Label    string // the model's own name (not translated)
	// Text, when set, is the label to show instead of Label, translated (a local family: a kind
	// of server, not a model's own name).
	Text i18n.Msg
	// Op is what the family does: OpGenerate or OpCutout.
	Op string
	// Endpoint, Price: the defaults of a new model of the family (price: micro-USD per image).
	Endpoint string
	Price    int64
	// PriceListed: the default price is the provider's own listed price per image; false: an
	// estimate (the provider's unit is not an image).
	PriceListed bool
	Caps        Capabilities
}

// Capabilities are what a family accepts.
type Capabilities struct {
	// MinReferences, MaxReferences: the references a job takes (0 and 0: text only; a ComfyUI
	// workflow's come from its image placeholders, Service.Family).
	MinReferences int
	MaxReferences int
	MaxImages     int
	// Transparency: the model draws a transparent background itself.
	Transparency bool
	// Aspects and Resolutions: the choices of a model sized by an aspect ratio and a resolution
	// (Gemini); Sizes: those of a model sized in pixels (GPT Image, FLUX). One or the other.
	Aspects     []string
	Resolutions []string
	Sizes       []Size
	// The defaults of the form.
	Aspect, Resolution string
	Size               Size
	// DoubleAt is a resolution that costs twice the price per image ("4K"), "" for none.
	DoubleAt string
	// OwnSize: the model sets the size of its images itself (a ComfyUI workflow without
	// {{width}} and {{height}}): no size is asked nor sent.
	OwnSize bool
	// Reasoning: the model takes a reasoning effort (Params.Reasoning).
	Reasoning bool
}

// PixelSized reports whether the family is sized in pixels.
func (c Capabilities) PixelSized() bool { return len(c.Sizes) > 0 }

// Size is an image size in pixels.
type Size struct {
	W, H int
}

// String returns "2048x1664".
func (s Size) String() string { return strconv.Itoa(s.W) + "x" + strconv.Itoa(s.H) }

// Label returns "2048 × 1664".
func (s Size) Label() string { return strconv.Itoa(s.W) + " × " + strconv.Itoa(s.H) }

// maxSide bounds a side of a requested size.
const maxSide = 16384

// ParseSize reads "2048x1664" (sides of 1 to maxSide pixels).
func ParseSize(s string) (Size, bool) {
	w, h, ok := strings.Cut(strings.TrimSpace(s), "x")
	if !ok {
		return Size{}, false
	}
	wi, err1 := strconv.Atoi(w)
	hi, err2 := strconv.Atoi(h)
	if err1 != nil || err2 != nil || wi <= 0 || hi <= 0 || wi > maxSide || hi > maxSide {
		return Size{}, false
	}
	return Size{wi, hi}, true
}

// Params are the parameters of a job besides its text and references, stored with it (JSON).
type Params struct {
	Aspect      string `json:"aspect_ratio,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	Transparent bool   `json:"transparent,omitempty"`
	// Reasoning is the effort a reasoning model puts before drawing ("high"; "": its default),
	// set by the server for the pose sheets (batch IG7).
	Reasoning string `json:"reasoning_effort,omitempty"`
}

// Summary returns the parameters on one line ("5:4, 2K", "2048 × 1664, transparent").
func (p Params) Summary(lang string) string {
	var parts []string
	if p.Aspect != "" {
		parts = append(parts, p.Aspect)
	}
	if p.Resolution != "" {
		parts = append(parts, p.Resolution)
	}
	if p.Width > 0 && p.Height > 0 {
		parts = append(parts, Size{p.Width, p.Height}.Label())
	}
	if p.Transparent {
		parts = append(parts, tr.T(lang, "transparent background"))
	}
	return strings.Join(parts, ", ")
}

// Request is one call to a provider.
type Request struct {
	Family   string
	Endpoint string
	Prompt   string
	// References are the reference images, PNG, already reduced (PrepareReference).
	References [][]byte
	Images     int
	Params     Params
	// Target is the local server of the job (fal: zero).
	Target Target
}

// Image is an image a provider returned.
type Image struct {
	Data        []byte
	ContentType string
}

// costFactor returns how many times the price per image a job's image costs (4K: twice).
func (f Family) costFactor(p Params) int64 {
	if f.Caps.DoubleAt != "" && p.Resolution == f.Caps.DoubleAt {
		return 2
	}
	return 1
}

// Estimate returns the estimated cost of a job, in micro-USD: the model's price per image,
// times the images, times the family's factor for the parameters.
func Estimate(m Model, f Family, images int, p Params) int64 {
	if images < 1 {
		images = 1
	}
	return m.PriceMicros * int64(images) * f.costFactor(p)
}

// checkParams checks the parameters of a request against the family's capabilities and
// returns them completed with the defaults.
func (f Family) checkParams(p Params, ve *ValidationError) Params {
	c := f.Caps
	if c.OwnSize {
		p.Aspect, p.Resolution, p.Width, p.Height = "", "", 0, 0
	} else if c.PixelSized() {
		p.Aspect, p.Resolution = "", ""
		if p.Width == 0 && p.Height == 0 {
			p.Width, p.Height = c.Size.W, c.Size.H
		}
		ok := false
		for _, s := range c.Sizes {
			if s.W == p.Width && s.H == p.Height {
				ok = true
			}
		}
		if !ok {
			ve.add("size", tr.N("Choose one of the sizes of the list."))
		}
	} else {
		p.Width, p.Height = 0, 0
		if p.Aspect == "" {
			p.Aspect = c.Aspect
		}
		if p.Resolution == "" {
			p.Resolution = c.Resolution
		}
		if !contains(c.Aspects, p.Aspect) {
			ve.add("aspect", tr.N("Choose one of the aspect ratios of the list."))
		}
		if !contains(c.Resolutions, p.Resolution) {
			ve.add("resolution", tr.N("Choose one of the resolutions of the list."))
		}
	}
	if !c.Reasoning {
		p.Reasoning = ""
	}
	if p.Transparent && !c.Transparency {
		ve.add("transparent", tr.N("This model cannot draw a transparent background."))
	}
	return p
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// String describes a family for the logs.
func (f Family) String() string { return fmt.Sprintf("%s/%s", f.Provider, f.ID) }

// Local reports whether the family runs on a server of the operator (ComfyUI, OpenAI-compatible).
func (f Family) Local() bool { return IsLocal(f.Provider) }
