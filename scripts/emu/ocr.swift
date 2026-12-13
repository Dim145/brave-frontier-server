// ocr.swift: the text of a game screenshot with its positions, read by macOS's Vision framework.
// The game draws everything in OpenGL (cocos2d-x): uiautomator sees one SurfaceView and no text,
// so OCR is the text view of a game screen, a few hundred tokens instead of an image.
//
// Built on first use and run by scripts/emu.sh (commands read, tap-text, wait-text). By hand:
//   xcrun swiftc -O scripts/emu/ocr.swift -o data/emu/bin/bf-ocr
//   data/emu/bin/bf-ocr screen.png [--boxes] [--region X1,Y1,X2,Y2] [--min-confidence 0.3]
// One line per text, top to bottom then left to right: "X,Y  text", X,Y being the text's centre
// in the image's pixels (the device's pixels for a full-resolution screencap, ready for a tap).
// --boxes adds the box and the confidence; --region keeps the texts whose centre is inside.
// Vision needs services the Claude Code sandbox blocks: run it outside the sandbox, like adb.
import CoreGraphics
import Foundation
import ImageIO
import Vision

func fail(_ message: String) -> Never {
    FileHandle.standardError.write((message + "\n").data(using: .utf8)!)
    exit(2)
}

var args = Array(CommandLine.arguments.dropFirst())
var boxes = false
var minConfidence: Float = 0.3
var region: [Int]?
var path: String?
while !args.isEmpty {
    let a = args.removeFirst()
    switch a {
    case "--boxes": boxes = true
    case "--min-confidence":
        guard let v = args.first, let f = Float(v) else { fail("--min-confidence needs a number") }
        minConfidence = f
        args.removeFirst()
    case "--region":
        let parts = (args.first ?? "").split(separator: ",").compactMap { Int($0) }
        guard parts.count == 4, parts[0] <= parts[2], parts[1] <= parts[3] else {
            fail("--region needs X1,Y1,X2,Y2 with X1 <= X2 and Y1 <= Y2")
        }
        region = parts
        args.removeFirst()
    default: path = a
    }
}
guard let path else { fail("usage: bf-ocr <image.png> [--boxes] [--region X1,Y1,X2,Y2] [--min-confidence 0.3]") }
guard let src = CGImageSourceCreateWithURL(URL(fileURLWithPath: path) as CFURL, nil),
      let image = CGImageSourceCreateImageAtIndex(src, 0, nil)
else { fail("bf-ocr: cannot read \(path)") }
let w = Double(image.width), h = Double(image.height)

let request = VNRecognizeTextRequest()
request.recognitionLevel = .accurate  // .fast garbles the game's fonts ("FRONT,IER", "LOVINC")
request.usesLanguageCorrection = false  // unit, item and quest names are not dictionary words
request.recognitionLanguages = ["en-US"]
do {
    try VNImageRequestHandler(cgImage: image).perform([request])
} catch {
    fail("bf-ocr: Vision failed (\(error)); inside the Claude Code sandbox, run it outside")
}

struct Line { let text: String; let x1, y1, x2, y2: Int; let conf: Float
    var cx: Int { (x1 + x2) / 2 }
    var cy: Int { (y1 + y2) / 2 }
}
var lines: [Line] = []
for obs in request.results ?? [] {
    guard let best = obs.topCandidates(1).first, best.confidence >= minConfidence else { continue }
    let b = obs.boundingBox  // normalised, origin at the bottom left
    let l = Line(text: best.string,
                 x1: Int(b.minX * w), y1: Int((1 - b.maxY) * h),
                 x2: Int(b.maxX * w), y2: Int((1 - b.minY) * h),
                 conf: best.confidence)
    if let r = region, !(r[0]...r[2] ~= l.cx && r[1]...r[3] ~= l.cy) { continue }
    lines.append(l)
}
// Reading order: texts whose tops are within ~20 px of each other share a row.
lines.sort { ($0.y1 / 20, $0.x1) < ($1.y1 / 20, $1.x1) }
for l in lines {
    var out = "\(l.cx),\(l.cy)  \(l.text)"
    if boxes { out += String(format: "  box=%d,%d,%d,%d conf=%.2f", l.x1, l.y1, l.x2, l.y2, l.conf) }
    print(out)
}
