package server

// The content type of a served file, like drogon: getContentType (HttpUtils.cc,
// fileTypeDatabase_) from the lowercase extension, then contentTypeToMime (with
// "; charset=utf-8" for text types). Unknown or missing extension:
// application/octet-stream.

import "strings"

var drogonMimes = func() map[string]string {
	m := map[string]string{}
	add := func(mime string, exts ...string) {
		for _, e := range exts {
			m[e] = mime
		}
	}
	add("audio/aac", "aac")
	add("audio/ac3", "ac3")
	add("audio/aiff", "aif", "aifc", "aiff")
	add("video/apg", "apg")
	add("audio/x-ape", "ape")
	add("image/apng", "apng")
	add("video/av01", "av1")
	add("video/x-msvideo", "avi")
	add("image/avif", "avif")
	add("image/bmp", "bmp")
	add("application/x-bzip", "bz")
	add("application/x-bzip2", "bz2")
	add("text/css; charset=utf-8", "css")
	add("text/csv; charset=utf-8", "csv")
	add("application/msword", "doc")
	add("application/vnd.openxmlformats-officedocument.wordprocessingml.document", "docx")
	add("application/vnd.ms-fontobject", "eot")
	add("audio/flac", "flac")
	add("image/gif", "gif")
	add("application/gzip", "gz")
	add("text/html; charset=utf-8", "htm", "html")
	add("image/icns", "icns")
	add("image/vnd.microsoft.icon", "ico")
	add("image/jp2", "j2k", "j2c", "jp2", "jpc", "jpf", "jpg2", "jpm", "jpx")
	add("application/java-archive", "jar")
	add("image/jpeg", "jpeg", "jpg")
	add("text/javascript; charset=utf-8", "js", "mjs")
	add("application/json; charset=utf-8", "json")
	add("application/x-xz", "lzma", "xz")
	add("audio/mpeg", "m1a", "m2a", "mp1", "mp2", "mp3", "mpa")
	add("video/mpeg", "m1v", "m2v", "mpe", "mpeg", "mpg", "mpv")
	add("video/mp2t", "m2ts", "ts")
	add("audio/mp4", "m4a")
	add("video/x-m4v", "m4v")
	add("audio/matroska", "mka")
	add("video/matroska", "mkv")
	add("image/x-mng", "mng")
	add("video/quicktime", "mov")
	add("video/mp4", "mp4")
	add("audio/ogg", "oga", "ogg")
	add("video/ogg", "ogv")
	add("application/x-font-opentype", "otf")
	add("application/pdf", "pdf")
	add("application/x-httpd-php", "php")
	add("image/png", "png")
	add("application/vnd.rar", "rar")
	add("image/svg+xml", "svg")
	add("application/x-tar", "tar")
	add("image/x-tga", "targa", "tga")
	add("image/tiff", "tif", "tiff")
	add("application/x-tgz", "tgz")
	add("audio/x-tta", "tta")
	add("application/x-font-truetype", "ttf")
	add("text/plain; charset=utf-8", "txt")
	add("audio/wav", "w64", "wav", "wave")
	add("application/wasm", "wasm")
	add("audio/webm", "weba")
	add("video/webm", "webm")
	add("image/webp", "webp")
	add("audio/x-ms-wma", "wma")
	add("application/font-woff", "woff")
	add("application/font-woff2", "woff2")
	add("audio/x-wavpack", "wv")
	add("application/xhtml+xml; charset=utf-8", "xht", "xhtml")
	add("application/xml; charset=utf-8", "xml")
	add("text/xsl; charset=utf-8", "xsl")
	add("application/zip", "zip")
	add("application/x-7z-compressed", "7z")
	return m
}()

// fileMime is drogon::getContentType(name) turned into a string (contentTypeToMime).
func fileMime(name string) string {
	ext := ""
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		ext = lowerASCII(name[dot+1:])
	}
	if m, ok := drogonMimes[ext]; ok {
		return m
	}
	return ctOctet
}
