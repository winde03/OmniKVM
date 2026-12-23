// Generate the native application icon set without network or third-party assets.
import Foundation
import CoreGraphics
import ImageIO

let rgb = CGColorSpaceCreateDeviceRGB()
func color(_ hex: Int, _ alpha: CGFloat = 1) -> CGColor {
    CGColor(red: CGFloat(hex>>16 & 255)/255, green: CGFloat(hex>>8 & 255)/255,
            blue: CGFloat(hex & 255)/255, alpha: alpha)
}
func draw(_ size:Int, _ file:String) {
    let ctx = CGContext(data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0,
                        space: rgb, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
    ctx.scaleBy(x: CGFloat(size)/1024, y: -CGFloat(size)/1024)
    ctx.translateBy(x:0,y:-1024)
    let box = CGPath(roundedRect: CGRect(x: 87, y: 87, width: 850, height: 850), cornerWidth: 196, cornerHeight: 196, transform: nil)
    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0,height: -CGFloat(size)*0.018),blur: CGFloat(size)*0.034,color: color(0x001128,0.42))
    ctx.addPath(box); ctx.setFillColor(color(0x0a1d35));ctx.fillPath()
    ctx.restoreGState()
    ctx.saveGState()
    ctx.addPath(box);ctx.clip()
    let bg = CGGradient(colorsSpace: rgb,colors:[color(0x294866),color(0x11243d),color(0x091729)] as CFArray,locations: nil)!
    ctx.drawLinearGradient(bg,start:CGPoint(x:150,y:90),end:CGPoint(x:470,y:966),options: [.drawsBeforeStartLocation,.drawsAfterEndLocation])
    for (x,y,tint) in [(835,112,0x33ffb3),(148,850,0x3365ff)] {
        let glow = CGGradient(colorsSpace:rgb,colors:[color(tint,0.52),color(tint,0)] as CFArray,locations:nil)!
        ctx.drawRadialGradient(glow,startCenter:CGPoint(x:x,y:y),startRadius:0,endCenter:CGPoint(x:x,y:y),endRadius:663,options:[])
    }
    ctx.addPath(box);ctx.setStrokeColor(color(0xaadeff,0.4));ctx.setLineWidth(10);ctx.strokePath()
    ctx.restoreGState()
    ctx.setLineCap(.round);ctx.setLineJoin(.round)
    for i in 0..<4 {
        ctx.saveGState()
        ctx.translateBy(x:512,y:512)
        ctx.rotate(by:CGFloat(i) * .pi/2)
        ctx.move(to:CGPoint(x:-104,y:-255));ctx.addLine(to:CGPoint(x:-190,y:-255))
        ctx.addQuadCurve(to:CGPoint(x:-255,y:-190),control:CGPoint(x:-255,y:-255))
        ctx.addLine(to:CGPoint(x:-255,y:-104))
        ctx.setLineWidth(size<=32 ? 66 : 53)
        ctx.setStrokeColor(color([0x93eaff,0x76ffd0,0x90c9ff,0x74a7ff][i]));ctx.strokePath()
        ctx.restoreGState()
    }
    ctx.saveGState()
    ctx.setShadow(offset:CGSize(width:0,height: -CGFloat(size)*0.011),blur:CGFloat(size)*0.02,color:color(0x0c0f20,0.55))
    ctx.move(to:CGPoint(x:378,y:362))
    for (x,y) in [(692,498),(560,545),(504,681)]{ctx.addLine(to:CGPoint(x:x,y:y))}
    ctx.closePath()
    ctx.setLineWidth(36);ctx.setStrokeColor(color(0xe9fcff));ctx.setFillColor(color(0xe9fcff));ctx.drawPath(using:.fillStroke)
    ctx.restoreGState()
    let destination=CGImageDestinationCreateWithURL(URL(fileURLWithPath:file) as CFURL,"public.png" as CFString,1,nil)!
    CGImageDestinationAddImage(destination,ctx.makeImage()!,nil)
    precondition(CGImageDestinationFinalize(destination))
}
for n in [16,32,128,256,512] {
    draw(n, "build/OmniKVM.iconset/icon_\(n)x\(n).png")
    draw(2*n, "build/OmniKVM.iconset/icon_\(n)x\(n)@2x.png")
}
