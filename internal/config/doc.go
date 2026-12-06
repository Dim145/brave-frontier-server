// Package config gathers what configures the server, apart from the environment variables
// themselves (read by cmd/bfserver/settings.go):
//   - Value: Json::Value (jsoncpp), the form in which ServerCache::Setup and the
//     archivers receive the "server" section of the GimuServer plugin;
//   - ServerConfig (drogon/ServerConfig.hpp), same keys and same defaults as the C++ server;
//   - the defaults of the C++ server's features.json and notice_info.json (system.go), which
//     BF_FEATURES, BF_NOTICE_ID and BF_NOTICE_URL replace;
//   - File: drogon's config.json, read like jsoncpp; the server no longer uses it
//     (configuration through the environment), the tests read the oracle's one with it.
package config
