package cache

import "sync/atomic"

var instance atomic.Pointer[ServerCache]

// Instance returns the server cache: theServer()->cache() (utils/Macros.hpp, GimuServer::cache()).
// Nil as long as GimuServer (batch F) has not installed it with SetInstance, after Setup.
func Instance() *ServerCache { return instance.Load() }

// SetInstance installs the process cache (GimuServer::initAndStart).
func SetInstance(c *ServerCache) { instance.Store(c) }
