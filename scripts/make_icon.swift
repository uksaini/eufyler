import AppKit
import Foundation

let folder = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
for (size, name) in [(16,"icon_16x16"),(32,"icon_16x16@2x"),(32,"icon_32x32"),(64,"icon_32x32@2x"),(128,"icon_128x128"),(256,"icon_128x128@2x"),(256,"icon_256x256"),(512,"icon_256x256@2x"),(512,"icon_512x512"),(1024,"icon_512x512@2x")] {
 let bitmap=NSBitmapImageRep(bitmapDataPlanes:nil,pixelsWide:size,pixelsHigh:size,bitsPerSample:8,samplesPerPixel:4,hasAlpha:true,isPlanar:false,colorSpaceName:.deviceRGB,bytesPerRow:0,bitsPerPixel:0)!
 NSGraphicsContext.saveGraphicsState();NSGraphicsContext.current=NSGraphicsContext(bitmapImageRep:bitmap)
 let transform=NSAffineTransform();transform.translateX(by:0,yBy:CGFloat(size));transform.scaleX(by:CGFloat(size)/64,yBy:-CGFloat(size)/64);transform.concat()
 NSColor(calibratedRed:36/255,green:39/255,blue:37/255,alpha:1).setFill();NSBezierPath(roundedRect:NSRect(x:0,y:0,width:64,height:64),xRadius:15,yRadius:15).fill()
 let outline=NSBezierPath();outline.move(to:NSPoint(x:43,y:18));outline.line(to:NSPoint(x:22,y:18));outline.line(to:NSPoint(x:22,y:46));outline.line(to:NSPoint(x:43,y:46));outline.move(to:NSPoint(x:22,y:32));outline.line(to:NSPoint(x:39,y:32));outline.lineWidth=6;outline.lineJoinStyle = .round
 NSColor(calibratedRed:236/255,green:231/255,blue:217/255,alpha:1).setStroke();outline.stroke()
 let accent=NSBezierPath();accent.move(to:NSPoint(x:43,y:32));accent.line(to:NSPoint(x:46,y:32));accent.lineWidth=6;NSColor(calibratedRed:215/255,green:166/255,blue:90/255,alpha:1).setStroke();accent.stroke()
 NSGraphicsContext.restoreGraphicsState();try bitmap.representation(using:.png,properties:[:])!.write(to:folder.appendingPathComponent(name+".png"))
}
