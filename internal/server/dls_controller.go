package server

// Port of controller/DlsController.cpp, of the /dls block of ServerCache::Setup and of
// BfCrypt::BuildSREE: server discovery, encrypted (SREE).

import (
	"errors"
	"fmt"
	"net/http"

	"bfserver/internal/crypto"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// maxSreeBase64: the Android client copies SREE into a 512-byte buffer with __memcpy_chk;
// beyond that, it stops dead.
const maxSreeBase64 = 512

// BuildSREE is BfCrypt::BuildSREE, AES-128-CBC (the client's fixed key and IV), PKCS#7
// padding, Base64; error beyond 512 characters.
func BuildSREE(inputJSON []byte) (*packets.Sree, error) {
	body := crypto.EncryptDLS(inputJSON)
	if len(body) > maxSreeBase64 {
		return nil, fmt.Errorf("SREE payload is %d base64 chars; the Android client aborts above %d. Shorten the hosts or wallpaper path",
			len(body), maxSreeBase64)
	}
	return &packets.Sree{Body: body}, nil
}

// DlsConfig holds the settings of plugins[0].config.server that the /dls block of
// ServerCache::Setup reads.
type DlsConfig struct {
	PublicHost   string // public_host ("": see NewDls)
	ResourceHost string // resource_host ("": public_host)
	GameVersion  uint32 // game_version
	Wallpaper    string // wallpaper_banner
}

// BuildDls is m_dls of ServerCache::Setup, the body of /dls for a given public host.
func BuildDls(cfg DlsConfig, publicHost string) ([]byte, error) {
	dls := packets.GameDls{
		GameIP:     publicHost,
		ResourceIP: cfg.ResourceHost,
		Version:    packets.I32Str(cfg.GameVersion), // asUInt() stored in an i32::str
		GumiliveIP: publicHost + "/",
		BgImage:    cfg.Wallpaper,
	}
	if dls.ResourceIP == "" {
		dls.ResourceIP = publicHost
	}
	sree, err := BuildSREE(packets.Marshal(&dls))
	if err != nil {
		return nil, err
	}
	return packets.Marshal(sree), nil
}

// NewDls returns Deps.Dls.
//
// With a public_host, the body is built once, at startup, like the C++ cache (an error
// prevents startup: "Cannot encrypt SREE cache json").
//
// Go extension: an empty public_host announces the host each client asked for (Host
// header), to serve both the phone and the emulator. The C++ server would announce the
// listening address (GetDrogonBindHostname, 0.0.0.0:9960), unreachable.
func NewDls(cfg DlsConfig) (func(*http.Request) ([]byte, error), error) {
	if cfg.PublicHost != "" {
		body, err := BuildDls(cfg, cfg.PublicHost)
		if err != nil {
			return nil, errors.New("Cannot encrypt SREE cache json: " + err.Error())
		}
		return func(*http.Request) ([]byte, error) { return body, nil }, nil
	}
	return func(r *http.Request) ([]byte, error) {
		host, ok := announcedHost(r.Host)
		if !ok {
			return nil, fmt.Errorf("host header unusable for /dls: %q", r.Host)
		}
		return BuildDls(cfg, host)
	}, nil
}

// announcedHost returns the Host header, if it contains only a name, an address and a port.
func announcedHost(host string) (string, bool) {
	if host == "" || len(host) > 253 {
		return "", false
	}
	for _, c := range host {
		ok := c == '.' || c == '-' || c == ':' || c == '[' || c == ']' ||
			(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !ok {
			return "", false
		}
	}
	return host, true
}

// handleDls is DlsController::HandleDls (GET /dls), the cached body, in JSON.
func (s *Server) handleDls(rc *reqCtx) {
	log := handlers.TryOpenHTTPDumpLog("DLS")
	defer log.Close()
	log.Request(rc.r, rc.body).Str("\n")

	body, err := s.d.Dls(rc.r)
	if err != nil {
		// Go extension only (requested host unusable): the C++ server never fails here.
		s.log.Warn("/dls: " + err.Error())
		rc.send(statusResponse(http.StatusBadRequest))
		return
	}
	log.Str(string(body))

	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.body = body
	rc.send(resp)
}
