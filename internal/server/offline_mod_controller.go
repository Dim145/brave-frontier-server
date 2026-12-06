package server

// Port of controller/OfflineModController.cpp: settings read by the libcurl shim of the
// offline proxy (not by the client itself).

import "strconv"

// handleFpsCap is OfflineModController::HandleFpsCap (GET /offline_mod/fps_cap), the
// frames-per-second cap as plain text ("60"; 0: no cap).
func (s *Server) handleFpsCap(rc *reqCtx) {
	var fpsCap uint32 = 60
	if s.d.FpsCap != nil {
		fpsCap = s.d.FpsCap()
	}
	resp := newResponse()
	resp.setContentType(ctPlain)
	resp.body = []byte(strconv.FormatUint(uint64(fpsCap), 10))
	rc.send(resp)
}
