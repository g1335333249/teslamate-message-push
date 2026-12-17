// Render a single opaque 1024px source icon before XcodeGen scans the catalog.
import AppKit
import CoreGraphics

let directory = URL(fileURLWithPath: "App/Images.xcassets/AppIcon.appiconset")
try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
let info = #"{"info":{"author":"xcode","version":1},"images":[{"filename":"Mile.png","idiom":"universal","platform":"ios","size":"1024x1024"}]}"#
try info.write(to: directory.appendingPathComponent("Contents.json"), atomically: true, encoding: .utf8)
let rgb = CGColorSpaceCreateDeviceRGB()
let canvas = CGContext(data: nil, width: 1024, height: 1024, bitsPerComponent: 8, bytesPerRow: 0,
                       space: rgb, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
let colors: [CGColor] = [CGColor(red: 0.06, green: 0.28, blue: 0.32, alpha: 1),
                         CGColor(red: 0.01, green: 0.05, blue: 0.12, alpha: 1)]
canvas.drawLinearGradient(CGGradient(colorsSpace: rgb, colors: colors as CFArray, locations: nil)!,
                          start: CGPoint(x: 120, y: 1024), end: CGPoint(x: 850, y: 0), options: [])
let mint = CGColor(red: 0.32, green: 1, blue: 0.79, alpha: 1)
canvas.setStrokeColor(mint)
canvas.setLineWidth(52)
canvas.setLineCap(.round)
canvas.addArc(center: CGPoint(x: 512, y: 526), radius: 342, startAngle: -.pi * 0.22, endAngle: .pi * 1.22, clockwise: false)
canvas.strokePath()
canvas.setFillColor(CGColor(gray: 1, alpha: 1))
canvas.move(to: CGPoint(x: 512, y: 755))
canvas.addLine(to: CGPoint(x: 764, y: 205))
canvas.addLine(to: CGPoint(x: 512, y: 345))
canvas.addLine(to: CGPoint(x: 260, y: 205))
canvas.fillPath()
canvas.setFillColor(mint)
canvas.move(to: CGPoint(x: 512, y: 755))
canvas.addLine(to: CGPoint(x: 764, y: 205))
canvas.addLine(to: CGPoint(x: 512, y: 345))
canvas.fillPath()
let rep = NSBitmapImageRep(cgImage: canvas.makeImage()!)
try rep.representation(using: .png, properties: [:])!.write(to: directory.appendingPathComponent("Mile.png"))

let watchURL = URL(fileURLWithPath: "Watch/Assets.xcassets/WatchIcon.appiconset")
try FileManager.default.createDirectory(at: watchURL, withIntermediateDirectories: true)
try #"{"info":{"author":"xcode","version":1}}"#.write(to: watchURL.deletingLastPathComponent().appendingPathComponent("Contents.json"),atomically:true,encoding:.utf8)
let watchInfo = #"{"info":{"author":"xcode","version":1},"images":[{"filename":"Mile.png","idiom":"universal","platform":"watchos","size":"1024x1024"}]}"#
try watchInfo.write(to:watchURL.appendingPathComponent("Contents.json"),atomically:true,encoding:.utf8)
try FileManager.default.copyItem(at:directory.appendingPathComponent("Mile.png"),to:watchURL.appendingPathComponent("Mile.png"))
