// Package metrics: metrics in the Prometheus text format, written by hand (no external
// module). Self-contained: it imports nothing from the game server.
//
// Wiring:
//
//	metrics.Middleware(next)            // wraps the http.Handler of the game port
//	metrics.ObserveHandler(nom, d, err) // once per game request (dispatch)
//	metrics.RegisterGauge(...)          // gauges fed by a function (sessions…)
//	metrics.RegisterGaugeVec(...)       // labeled gauges fed by a function (image jobs…)
//	metrics.Handler()                   // GET /metrics, on the operations listener
//
// Exposed series:
//
//	bf_game_requests_total{handler,result}              game requests (ok|error)
//	bf_game_request_duration_seconds{handler}           duration histogram
//	bf_http_requests_total{route,code}                  HTTP requests
//	bf_http_request_duration_seconds{route}             duration histogram
//	bf_http_requests_in_flight                          requests in flight
//	bf_sessions_active                                  (gauge supplied by the caller)
//	go_goroutines, go_memory_*_bytes, go_gc_cycles_total, process_start_time_seconds
//
// Cost: the counters are atomics; the only allocation per request is the first appearance
// of a label (handler, route+code). Rendering a scrape reuses a buffer.
package metrics
