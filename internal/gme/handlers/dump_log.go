package handlers

// The "extra_log" part of drogon/GimuServer: one dump file per request
// (http_log_<id>_<YYYYMMDD_HHMMSS>.log) and the log of missing files (dlc_404.log). The file
// itself is util.DumpLog (utils/DumpLog.hpp, batch C). Nothing is written until
// ConfigureDumpLogs has enabled the dumps (extra_log.enable).
// The directory goes through internal/storage: under the root of an S3 bucket, the dumps are
// objects of the bucket.

import (
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/util"
)

// DumpLogConfig is plugins[0].config.extra_log from config.json.
type DumpLogConfig struct {
	Enable          bool   // enable
	Directory       string // directory ("./log")
	HTTPLogPrefix   string // http_log_prefix ("http_log")
	HTTPLogSuffix   string // http_log_suffix (".log")
	DlcErrorLogName string // dlc_error_log_name ("dlc_404.log")
}

var dumpLogs = struct {
	mu         sync.RWMutex
	haveLog    bool
	httpPrefix string // <directory>/<http_log_prefix>
	httpSuffix string
	dlc        *util.DumpLog
}{dlc: &util.DumpLog{}}

// ConfigureDumpLogs is the start of GimuServer::initAndStart. The directory is created if it is
// missing (one level only, like std::filesystem::create_directory); otherwise the dumps stay
// disabled. The DLC log is opened (and truncated) right away.
func ConfigureDumpLogs(cfg DumpLogConfig, log *slog.Logger) {
	if log == nil {
		log = Logger()
	}
	dumpLogs.mu.Lock()
	defer dumpLogs.mu.Unlock()
	_ = dumpLogs.dlc.Close()
	dumpLogs.haveLog, dumpLogs.dlc = false, &util.DumpLog{}
	if !cfg.Enable {
		return
	}
	dumpLogs.httpPrefix = filepath.Join(cfg.Directory, cfg.HTTPLogPrefix)
	dumpLogs.httpSuffix = cfg.HTTPLogSuffix
	if st, err := storage.Stat(cfg.Directory); err != nil || !st.IsDir() {
		if err := storage.Mkdir(cfg.Directory, 0o755); err != nil {
			log.Warn("Cannot create log directory!")
			return
		}
	}
	dumpLogs.haveLog = true
	dumpLogs.dlc.OpenLimited(filepath.Join(cfg.Directory, cfg.DlcErrorLogName), util.DlcLogMaxBytes)
}

// TryOpenHTTPDumpLog is GimuServer::tryOpenHttpDumpLog: a closed dump (never nil) if the
// dumps are disabled. The name carries the local time to the second: two requests with the
// same id in the same second share the file (the second one overwrites it).
// Close with Close.
func TryOpenHTTPDumpLog(reqID string) *util.DumpLog {
	dumpLogs.mu.RLock()
	defer dumpLogs.mu.RUnlock()
	log := &util.DumpLog{}
	if dumpLogs.haveLog {
		log.Open(dumpLogs.httpPrefix + "_" + reqID + "_" + time.Now().Format("20060102_150405") + dumpLogs.httpSuffix)
	}
	return log
}

// DlcLog is logDlc(), the log of missing game files (dlc_404.log); never nil.
func DlcLog() *util.DumpLog {
	dumpLogs.mu.RLock()
	defer dumpLogs.mu.RUnlock()
	return dumpLogs.dlc
}
