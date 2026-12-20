// Package imagegen generates images for the creation workshop with an AI provider
// (docs/web/imagegen.md, study IG1, IG2 and IG5): the settings (provider key, local servers,
// models, monthly cap), the ComfyUI workflows, the jobs, the background worker that calls the
// provider, and the candidates it keeps under the overlay. The "Image generation" admin module
// (internal/webadmin/imagegen) is its page.
//
// The whole feature is off unless BF_IMAGEGEN=true: without it nothing of this package runs
// (no worker, no route), and the game's responses do not change either way.
//
//   - Providers sit behind the Provider interface: fal.ai (fal.go), and the image servers of the
//     operator (local.go): ComfyUI (comfyui.go) and the OpenAI-compatible images API
//     (openai.go). A model of the settings names a provider, a family (the request schema,
//     written in the code), an endpoint (editable: a new endpoint of a known family needs no
//     code) and, for a local provider, the server it runs on.
//   - The references of a job are game units' illustrations or uploads, reduced to 1,024 pixels
//     and flattened on a dark background before they are sent. A fal.ai job has at least one; a
//     local model may draw from the text alone.
//   - The candidates are written under the overlay, <balance_root>/workshop/generated/
//     <sha256>.png, each with its record (<sha256>.json) and a thumbnail (<sha256>.thumb.png).
//   - Money is counted in millionths of a US dollar (micro-USD); the costs are estimates (the
//     price per image of each model, set by the owner), checked against a monthly cap before a
//     job is accepted.
package imagegen

import (
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/imagegen")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Job states.
const (
	StateQueued  = "queued"
	StateRunning = "running"
	StateDone    = "done"
	StateError   = "error"
)

// States lists the job states, in their order of life.
var States = []string{StateQueued, StateRunning, StateDone, StateError}

// Micro is one US dollar in micro-USD.
const Micro = 1_000_000

var (
	// ErrConflict: the settings changed since the form was read (revision).
	ErrConflict = errors.New("imagegen: settings changed meanwhile")
	// ErrNotFound: no such job or candidate.
	ErrNotFound = errors.New("imagegen: not found")
)

// FieldError is a rejected field of a form.
type FieldError struct {
	Field string
	Msg   i18n.Msg
}

// ValidationError holds the rejected fields of a form, in the order of the form.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Msg.String()
	}
	return "imagegen: rejected: " + strings.Join(parts, "; ")
}

// Unwrap returns the first message as an *i18n.Error (i18n.Localize).
func (e *ValidationError) Unwrap() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return &i18n.Error{Msg: e.Fields[0].Msg}
}

// Field returns the message of a field (zero: none).
func (e *ValidationError) Field(name string) i18n.Msg {
	for _, f := range e.Fields {
		if f.Field == name {
			return f.Msg
		}
	}
	return i18n.Msg{}
}

// add records a rejected field.
func (e *ValidationError) add(field string, msg i18n.Msg) {
	e.Fields = append(e.Fields, FieldError{field, msg})
}

// orNil returns e, or nil when no field was rejected.
func (e *ValidationError) orNil() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}

// FormatUSD writes an amount of micro-USD in dollars: two decimals, more for a small amount
// ("$0.15", "$20.00", "$0.009"), with a comma in French.
func FormatUSD(micros int64, lang string) string {
	neg := micros < 0
	if neg {
		micros = -micros
	}
	whole, frac := micros/Micro, micros%Micro
	digits := fmt.Sprintf("%06d", frac)
	digits = strings.TrimRight(digits, "0")
	for len(digits) < 2 {
		digits += "0"
	}
	sep := "."
	if lang == "fr" {
		sep = ","
	}
	s := strconv.FormatInt(whole, 10) + sep + digits
	if neg {
		s = "-" + s
	}
	if lang == "fr" {
		return s + " $"
	}
	return "$" + s
}

// ParseUSD reads an amount of US dollars typed in a form ("0.15", "0,15", "$20", "20 $") into
// micro-USD; false if it is not a non-negative number with at most six decimals.
func ParseUSD(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "$"), "$"))
	s = strings.ReplaceAll(s, ",", ".")
	if s == "" || strings.Count(s, ".") > 1 {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 6 || len(whole) > 9 {
		return 0, false
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	f := int64(0)
	if frac != "" {
		f, _ = strconv.ParseInt((frac + "000000")[:6], 10, 64)
	}
	return w*Micro + f, true
}
