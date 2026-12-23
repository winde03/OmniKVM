// No AppKit windows or input hooks. Build with clang -fblocks -framework
// AppKit -framework ImageIO -framework CoreGraphics -framework Foundation.
#include <assert.h>
#include "../window_darwin.m"

bool omniSuspended(void) { return false; }
int omniFloatInput(unsigned long long t, unsigned long long r, int kind, int x, int y, int code, int mods, int dx, int dy, char *text) { return 1; }
void omniFloatKey(unsigned long long token, int active) {}
void omniFloatDrawn(unsigned long long token) {}

static void testDecode(CFStringRef type) {
    CGColorSpaceRef color=CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx=CGBitmapContextCreate(NULL,32,16,8,0,color,(CGBitmapInfo)kCGImageAlphaNoneSkipLast);
    assert(ctx);
    CGContextSetRGBFillColor(ctx,.2,.4,.7,1);
    CGContextFillRect(ctx,CGRectMake(0,0,32,16));
    CGImageRef frame=CGBitmapContextCreateImage(ctx);
    NSMutableData *data=[NSMutableData data];
    CGImageDestinationRef dest=CGImageDestinationCreateWithData((CFMutableDataRef)data,type,1,NULL);
    CGImageDestinationAddImage(dest,frame,NULL);
    assert(CGImageDestinationFinalize(dest));
    CFRelease(dest);
    CGImageRef decoded=createWindowImage(data.bytes,data.length);
    assert(decoded && CGImageGetWidth(decoded)==32 && CGImageGetHeight(decoded)==16);
    CGImageRelease(decoded);
    CGImageRelease(frame);
    CGContextRelease(ctx);
    CGColorSpaceRelease(color);
}

int main(void) {
    assert(!(floatStyle & NSWindowStyleMaskTitled));
    assert(floatStyle & NSWindowStyleMaskResizable);
    NSSize retina=NSMakeSize(1920,1080), area=NSMakeSize(1600,1000);
    assert(NSEqualSizes(displaySize(retina,area,2,NO),NSMakeSize(960,540)));
    assert(NSEqualSizes(displaySize(retina,area,2,YES),NSMakeSize(1600,900)));
    assert(NSEqualSizes(displaySize(retina,area,1,NO),NSMakeSize(1600,900)));
    assert(NSEqualSizes(displaySize(NSMakeSize(801,599),area,2,NO),NSMakeSize(400.5,299.5)));
    assert(NSEqualSizes(displaySize(NSMakeSize(900,1600),NSMakeSize(800,800),1,NO),NSMakeSize(450,800)));
    assert(NSEqualSizes(displaySize(NSZeroSize,area,1,NO),NSZeroSize));
    NSRect f=placedFrame(NSMakeRect(-1600,0,1600,1000),NSMakeSize(960,540),NSMakePoint(-10,1010),2);
    assert(NSEqualRects(f,NSMakeRect(-960,460,960,540)));
    NSRect r=NSMakeRect(0,0,960,540);
    NSSize s=NSMakeSize(3840,2160);
    assert(NSEqualPoints(clientPoint(r,s,NSMakePoint(0,539.999)),NSMakePoint(0,0)));
    assert(NSEqualPoints(clientPoint(r,s,NSMakePoint(480,270)),NSMakePoint(1920,1080)));
    assert(NSEqualPoints(clientPoint(r,s,NSMakePoint(959.999,0)),NSMakePoint(3839,2159)));
    assert(NSEqualPoints(clientPoint(r,s,NSMakePoint(-5,3000)),NSMakePoint(0,0)));
    assert(inMoveStrip(r,NSMakePoint(240,515)));
    assert(!inMoveStrip(r,NSMakePoint(240,513)));
    assert(!inMoveStrip(NSMakeRect(0,0,100,30),NSMakePoint(5,15)));
    assert(!movedBeyondClick(NSMakePoint(10,10),NSMakePoint(12,12)));
    assert(movedBeyondClick(NSMakePoint(10,10),NSMakePoint(10,14)));
    @autoreleasepool {
        NSRect top=revealRegion(r), close=closeRect(r);
        assert(NSContainsRect(top,close));
        assert(NSPointInRect(NSMakePoint(900,539),top));
        assert(!NSPointInRect(NSMakePoint(900,400),top));
        assert(NSPointInRect(NSMakePoint(18,522),close));
        assert(!NSPointInRect(NSMakePoint(200,522),close));
        NSRect area=NSMakeRect(-1600,0,1600,1000);
        NSRect first=NSMakeRect(-960,460,960,540);
        NSArray *windows=@[[NSValue valueWithRect:first]];
        NSRect second=cascadeFrame(area,first,windows);
        assert(NSContainsRect(area,second) && !NSEqualRects(first,second));
        NSRect third=cascadeFrame(area,first,[windows arrayByAddingObject:[NSValue valueWithRect:second]]);
        assert(NSContainsRect(area,third) && !NSEqualRects(third,first) && !NSEqualRects(third,second));
        NSRect other=NSMakeRect(-1600,0,200,150);
        assert(NSEqualRects(cascadeFrame(area,other,windows),other));
        assert(NSEqualRects(cascadeFrame(area,area,@[[NSValue valueWithRect:area]]),area));
        testDecode(CFSTR("public.png"));
        testDecode(CFSTR("public.jpeg"));
        assert(!createWindowImage(NULL,0));
        assert(!createWindowImage("bad",3));
    }
}
