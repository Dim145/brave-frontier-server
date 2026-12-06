// Package boot ports the gme/common modules of batch L1 (login, home, player): one Go file
// per C++ file, same function names in CamelCase, SQL copied word for word. The handlers are
// in internal/gme/handlers/boot.
//
//	mst_versions.go    MstVersions.hpp    downloadable MST tables (KeC10fuL of Initialize)
//	news_posts.go      NewsPosts.hpp/.cpp operator announcements (NoticeInfo, Pj6zDW3m)
//	feature_gates.go   FeatureGates.hpp   home screen padlocks (2375D38i)
//	feature_visits.go  FeatureVisits.hpp  screens already visited (2386Diw1)
//	trophies.go        Trophies.hpp       trophy tiers (H18CjPKI)
//
// The modules of other batches that Initialize, UserInfo and their neighbours aggregate are
// called directly in their packages (internal/gme/inventory, challenge, raid, summon, events,
// mission); gme::dungeonKeyState is defined with the handlers of DungeonKey.cpp
// (internal/gme/handlers/mission).
//
// # Startup (cmd/bfserver)
//
// GimuServer.cpp has no loader for these modules. The Go server only needs the directories
// the C++ server reads through drogon and through its current directory:
//
//	boot.SetDirs(documentRoot, baseDir) // getDocumentRoot() and the chdir of the C++ server
//
// # Conventions
//
// As in internal/gme: a C++ exception becomes a returned error, the getters of internal/db
// panic like as<T>(), the default parameters of the C++ server are passed explicitly.
// Renaming forced by Go (type and function of the same name): newsNotice → GetNewsNotice.
package boot
