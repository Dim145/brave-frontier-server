package config

// The drogon config.json that gimuserverw receives (deploy/config.json,
// data/oracle/config.phase0.json): listeners, app, db_clients and plugins. The Go server reads
// the same file: the "GimuServer" plugin carries the "server" section (ServerCache::Setup,
// archivers) and "extra_log" (HTTP logs).
//
// The C++ server does a chdir into the file's directory before starting
// (standalone_frontend/main.cpp): all relative paths of the file start from there.
// File.Resolve does the same without changing the current directory.

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

// GimuServerPlugin is the name of the server's plugin in "plugins".
const GimuServerPlugin = "GimuServer"

// File is a config.json read the way drogon reads it.
type File struct {
	// Path is the absolute path of the file.
	Path string
	// Dir is its directory, base of the relative paths (the C++ chdir).
	Dir string
	// Root is the whole document.
	Root Value
}

// LoadFile reads and parses config.json.
func LoadFile(path string) (*File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return ParseFile(abs, data)
}

// ParseFile parses the content of a config.json located at path.
func ParseFile(path string, data []byte) (*File, error) {
	root, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("Configuration file format error! in %s:\n%w", path, err)
	}
	return &File{Path: path, Dir: filepath.Dir(path), Root: root}, nil
}

// Resolve makes p relative to the file's directory (unchanged if it is absolute or empty, or
// if the file has no known directory).
func (f *File) Resolve(p string) string {
	if f == nil || f.Dir == "" || p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(f.Dir, p)
}

// Plugin returns plugins[i].config of the named plugin, and true if it is declared.
func (f *File) Plugin(name string) (Value, bool) {
	for _, p := range f.Root.Member("plugins").Elems() {
		if n, err := p.Member("name").AsString(); err == nil && n == name {
			return p.Member("config"), true
		}
	}
	return Value{}, false
}

// GimuServer returns the configuration of the GimuServer plugin (what
// GimuServer::initAndStart receives).
func (f *File) GimuServer() Value {
	v, _ := f.Plugin(GimuServerPlugin)
	return v
}

// Server returns config["server"] of the GimuServer plugin (what ServerCache::Setup and the
// archivers receive).
func (f *File) Server() Value { return f.GimuServer().Member("server") }

// ExtraLog returns config["extra_log"] of the GimuServer plugin.
func (f *File) ExtraLog() Value { return f.GimuServer().Member("extra_log") }

// DocumentRoot returns app.document_root (getDocumentRoot()), "./" by default like drogon.
func (f *File) DocumentRoot() string {
	if s, err := f.Root.Member("app").Member("document_root").AsString(); err == nil && s != "" {
		return s
	}
	return "./"
}

// Listener is an entry of "listeners".
type Listener struct {
	Address string
	Port    uint16
	HTTPS   bool
}

// Listeners returns the declared listeners.
func (f *File) Listeners() []Listener {
	var out []Listener
	for _, l := range f.Root.Member("listeners").Elems() {
		addr, _ := l.Member("address").AsString()
		port, _ := l.Member("port").AsUInt()
		https, _ := l.Member("https").AsBool()
		out = append(out, Listener{Address: addr, Port: uint16(port), HTTPS: https})
	}
	return out
}

// BindHostname is GetDrogonBindHostname() (utils/Drogon.hpp): listeners[0].toIpPort(),
// "ip:port" or "[ip6]:port". Empty without a listener (the C++ server would read past the
// array).
func (f *File) BindHostname() string {
	ls := f.Listeners()
	if len(ls) == 0 {
		return ""
	}
	return net.JoinHostPort(ls[0].Address, strconv.Itoa(int(ls[0].Port)))
}

// HTTPBindHostname is GetDrogonHttpBindHostname(): "http://" + host + "/".
func (f *File) HTTPBindHostname() string { return "http://" + f.BindHostname() + "/" }
