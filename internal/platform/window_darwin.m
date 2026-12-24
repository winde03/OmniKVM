#import <AppKit/AppKit.h>
#import <ImageIO/ImageIO.h>
#include "native_darwin.h"
#include "window_darwin.h"
#include "video_darwin.h"

// Main queue only. The image is the *client area* in its entirety. AppKit's
// bottom-left points and Windows' top-left client pixels need exactly one flip.
static NSMutableDictionary<NSNumber *, NSWindow *> *floatWindows;
static const NSWindowStyleMask floatStyle = NSWindowStyleMaskBorderless | NSWindowStyleMaskResizable;

// A borderless window needs explicit keyboard eligibility for NSTextInputClient.
@interface OmniFloatWindow : NSWindow
@end

// Use backing pixels, not points, for 1:1. Round only at the display grid.
static NSSize displaySize(NSSize pixels, NSSize available, CGFloat backing, BOOL fill) {
    if (pixels.width<1 || pixels.height<1 || available.width<1 || available.height<1) return NSZeroSize;
    backing=MAX(1,backing);
    CGFloat scale=MIN(available.width/pixels.width, available.height/pixels.height);
    if (!fill) scale=MIN(scale, 1/backing);
    return NSMakeSize(MAX(1,round(pixels.width*scale*backing)/backing),
                      MAX(1,round(pixels.height*scale*backing)/backing));
}

static NSRect placedFrame(NSRect area, NSSize size, NSPoint topCenter, CGFloat backing) {
    backing=MAX(1,backing);
    CGFloat x=round((topCenter.x-size.width/2)*backing)/backing;
    CGFloat y=round((topCenter.y-size.height)*backing)/backing;
    return NSMakeRect(MAX(NSMinX(area),MIN(NSMaxX(area)-size.width,x)),
                      MAX(NSMinY(area),MIN(NSMaxY(area)-size.height,y)),size.width,size.height);
}

// Initial placements are independent of token order. Walk away from the
// drop corner when another window's top edge would be covered. Never
// move an existing window, or disturb the user's position on later frames.
static NSRect cascadeFrame(NSRect area, NSRect initial, NSArray<NSValue *> *occupied) {
    NSRect candidate=initial;
    CGFloat dx=NSMidX(initial)<=NSMidX(area) ? 32 : -32;
    CGFloat dy=NSMidY(initial)>=NSMidY(area) ? -32 : 32;
    for (NSUInteger i=0;i<occupied.count;i++) {
        BOOL conflict=NO;
        for (NSValue *value in occupied) {
            NSRect other=value.rectValue;
            if (fabs(NSMaxY(candidate)-NSMaxY(other)) < 26 &&
                NSWidth(NSIntersectionRect(candidate,other)) > .75*MIN(NSWidth(candidate),NSWidth(other))) {
                conflict=YES;
                break;
            }
        }
        if (!conflict) break;
        CGFloat x=MIN(NSMaxX(area)-NSWidth(initial),MAX(NSMinX(area),NSMinX(initial)+(i+1)*dx));
        CGFloat y=MIN(NSMaxY(area)-NSHeight(initial),MAX(NSMinY(area),NSMinY(initial)+(i+1)*dy));
        candidate.origin=NSMakePoint(x,y);
    }
    return candidate;
}

static NSRect revealRegion(NSRect bounds) {
    CGFloat h=MIN(40,NSHeight(bounds));
    return NSMakeRect(NSMinX(bounds),NSMaxY(bounds)-h,NSWidth(bounds),h);
}

static NSRect closeRect(NSRect bounds) {
    CGFloat d=MAX(0,MIN(28,MIN(NSWidth(bounds),NSHeight(bounds))-8));
    return NSMakeRect(NSMinX(bounds)+4,NSMaxY(bounds)-4-d,d,d);
}

static BOOL inMoveStrip(NSRect bounds, NSPoint p) {
    return NSPointInRect(p,bounds) && p.y>=NSMaxY(bounds)-MIN(26,NSHeight(bounds)/3);
}
static BOOL movedBeyondClick(NSPoint start, NSPoint now) {
    return hypot(now.x-start.x,now.y-start.y) >= 4;
}

static NSPoint clientPoint(NSRect dest, NSSize source, NSPoint p) {
    CGFloat x = floor((p.x - NSMinX(dest)) * source.width / NSWidth(dest));
    CGFloat y = floor((NSMaxY(dest) - p.y) * source.height / NSHeight(dest));
    return NSMakePoint(MAX(0, MIN(source.width-1, x)), MAX(0, MIN(source.height-1, y)));
}

static NSColor *rgb(CGFloat r, CGFloat g, CGFloat b) {
    return [NSColor colorWithSRGBRed:r/255 green:g/255 blue:b/255 alpha:1];
}

// This is a local control above the remote pixels. The larger hit area
// keeps the close action easy to use even on an inactive preview.
@interface OmniFloatCloseButton : NSButton
@end
@implementation OmniFloatCloseButton
- (BOOL)acceptsFirstMouse:(NSEvent *)e { return YES; }
- (BOOL)acceptsFirstResponder { return NO; }
- (void)drawRect:(NSRect)dirty {
    NSPoint c=NSMakePoint(NSMidX(self.bounds),NSMidY(self.bounds));
    CGFloat d=MIN(18,NSWidth(self.bounds));
    NSRect dot=NSMakeRect(c.x-d/2,c.y-d/2,d,d);
    [[NSColor colorWithWhite:0 alpha:.25] setFill];
    [[NSBezierPath bezierPathWithOvalInRect:NSInsetRect(dot,-1,-1)] fill];
    [(self.isHighlighted ? rgb(207,52,49) : rgb(255,95,87)) setFill];
    [[NSBezierPath bezierPathWithOvalInRect:dot] fill];
    NSBezierPath *mark=[NSBezierPath bezierPath];
    CGFloat r=d*.18;
    [mark moveToPoint:NSMakePoint(c.x-r,c.y-r)];
    [mark lineToPoint:NSMakePoint(c.x+r,c.y+r)];
    [mark moveToPoint:NSMakePoint(c.x-r,c.y+r)];
    [mark lineToPoint:NSMakePoint(c.x+r,c.y-r)];
    mark.lineWidth=1.6;
    mark.lineCapStyle=NSLineCapStyleRound;
    [rgb(94,18,15) setStroke];
    [mark stroke];
}
@end

static void label(NSString *value, NSRect box, NSColor *color, CGFloat size, BOOL bold, BOOL center) {
    NSMutableParagraphStyle *p = [[[NSMutableParagraphStyle alloc] init] autorelease];
    p.lineBreakMode = NSLineBreakByTruncatingTail;
    p.alignment = center ? NSTextAlignmentCenter : NSTextAlignmentLeft;
    NSFont *font = [NSFont systemFontOfSize:size weight:bold ? NSFontWeightSemibold : NSFontWeightRegular];
    [value drawInRect:box withAttributes:@{NSForegroundColorAttributeName:color, NSFontAttributeName:font, NSParagraphStyleAttributeName:p}];
}

static NSString *plainText(id s) {
    return [s isKindOfClass:NSAttributedString.class] ? [s string] : s;
}

@interface OmniFloatView : NSView <NSWindowDelegate, NSTextInputClient> {
    unsigned long long _token, _revision;
    CGImageRef _image;
    NSView<OmniVideoSurface> *_video;
    NSView *_labels;
    NSSize _pixels;
    NSPoint _anchor, _insertion, _lastHover;
    NSTimeInterval _hoverTime;
    int _pressed, _buttonMods;
    BOOL _armed, _fitted, _canGameKeys, _gameKeys;
    NSString *_status, *_marked, *_tip;
    NSEvent *_topDown;
    BOOL _warning, _showClose;
    OmniFloatCloseButton *_closeButton;
    NSTrackingArea *_topTracking;
    NSRange _selection;
}
- (instancetype)initAt:(NSPoint)anchor token:(unsigned long long)token;
- (void)showImage:(CGImageRef)image size:(NSSize)size revision:(unsigned long long)revision
           status:(NSString *)status surface:(Class)surface sample:(void *)sample;
- (void)drawLabels;
- (void)refreshLabels;
- (void)disarm;
- (BOOL)handleGameEvent:(NSEvent *)event;
- (void)setGameKeys:(BOOL)on;
@end

@implementation OmniFloatWindow
- (BOOL)canBecomeKeyWindow { return YES; }
- (BOOL)canBecomeMainWindow { return YES; }
- (void)performClose:(id)sender { [self close]; }
// Intercept only this focused floating view's game events, before AppKit
// applies text interpretation, navigation bindings or an input method.
- (void)sendEvent:(NSEvent *)event {
    if ((event.type==NSEventTypeKeyDown || event.type==NSEventTypeKeyUp ||
         event.type==NSEventTypeFlagsChanged) &&
        [self.contentView isKindOfClass:OmniFloatView.class] &&
        [(OmniFloatView *)self.contentView handleGameEvent:event]) return;
    [super sendEvent:event];
}
@end

// The composition and warning labels belong above the video surface, but
// neither overlay participates in hit testing or becomes first responder.
@interface OmniVideoLabels : NSView
@end
@implementation OmniVideoLabels
- (NSView *)hitTest:(NSPoint)point { return nil; }
- (void)drawRect:(NSRect)dirty { [(OmniFloatView *)self.superview drawLabels]; }
@end

@implementation OmniFloatView
- (void)refreshLabels {
    if (_labels) _labels.needsDisplay=YES;
    else self.needsDisplay=YES;
}

- (instancetype)initAt:(NSPoint)anchor token:(unsigned long long)token {
    if ((self = [super initWithFrame:NSMakeRect(0,0,680,445)])) {
        _anchor = anchor;
        _token = token;
        _pressed = -1;
        _status = [@"正在接收窗口画面…" copy];
        NSTrackingArea *tracking = [[NSTrackingArea alloc] initWithRect:NSZeroRect
            options:NSTrackingActiveInKeyWindow | NSTrackingInVisibleRect | NSTrackingMouseMoved
            owner:self userInfo:nil];
        [self addTrackingArea:tracking];
        [tracking release];
        _closeButton=[[[OmniFloatCloseButton alloc] initWithFrame:closeRect(self.bounds)] autorelease];
        _closeButton.title=@"";
        _closeButton.target=self;
        _closeButton.action=@selector(endPreview:);
        _closeButton.bordered=NO;
        _closeButton.focusRingType=NSFocusRingTypeNone;
        _closeButton.toolTip=@"仅关闭此浮窗，Windows 原窗口继续运行";
        [_closeButton setAccessibilityLabel:@"关闭此浮窗，保留 Windows 原窗口"];
        _closeButton.alphaValue=0;
        _closeButton.hidden=YES;
        [self addSubview:_closeButton];
        [NSNotificationCenter.defaultCenter addObserver:self selector:@selector(deactivate:)
                                               name:NSApplicationDidResignActiveNotification object:NSApp];
        [self setAccessibilityLabel:@"Windows 交互窗口"];
    }
    return self;
}

- (void)dealloc {
    [NSNotificationCenter.defaultCenter removeObserver:self];
    if (_image) CGImageRelease(_image);
    [_status release];
    [_tip release];
    [_topDown release];
    [_marked release];
    [super dealloc];
}

- (void)updateTrackingAreas {
    [super updateTrackingAreas];
    if (_topTracking) [self removeTrackingArea:_topTracking];
    _topTracking=[[[NSTrackingArea alloc] initWithRect:revealRegion(self.bounds)
        options:NSTrackingActiveAlways | NSTrackingMouseEnteredAndExited
        owner:self userInfo:nil] autorelease];
    [self addTrackingArea:_topTracking];
    _closeButton.frame=closeRect(self.bounds);
}

- (void)revealClose:(BOOL)visible {
    if (visible==_showClose) return;
    _showClose=visible;
    _closeButton.hidden=NO;
    [NSAnimationContext runAnimationGroup:^(NSAnimationContext *ctx) {
        ctx.duration=NSWorkspace.sharedWorkspace.accessibilityDisplayShouldReduceMotion ? 0 : .13;
        _closeButton.animator.alphaValue=visible ? 1 : 0;
    } completionHandler:^{
        if (!_showClose) _closeButton.hidden=YES;
    }];
}
- (void)mouseEntered:(NSEvent *)e {
    if (e.trackingArea==_topTracking) [self revealClose:YES];
}
- (void)mouseExited:(NSEvent *)e {
    if (e.trackingArea==_topTracking) [self revealClose:NO];
}

- (void)clearTip {
    [NSObject cancelPreviousPerformRequestsWithTarget:self selector:@selector(clearTip) object:nil];
    [_tip release];
    _tip=nil;
    [self refreshLabels];
}

- (void)tip:(NSString *)message warning:(BOOL)warning {
    [self clearTip];
    if (!message.length) return;
    _tip=[message copy];
    _warning=warning;
    [self performSelector:@selector(clearTip) withObject:nil afterDelay:warning ? 3.5 : 2.8];
}

- (void)place:(NSSize)pixels fill:(BOOL)fill {
    NSWindow *w=self.window;
    NSScreen *screen=w.screen ?: NSScreen.mainScreen;
    if (!_fitted) {
        for (NSScreen *candidate in NSScreen.screens) {
            if (NSPointInRect(_anchor,candidate.frame)) { screen=candidate; break; }
        }
    }
    NSRect area=NSInsetRect(screen.visibleFrame, 8, 8);
    NSSize size=displaySize(pixels,area.size,screen.backingScaleFactor,fill);
    if (NSEqualSizes(size,NSZeroSize)) return;
    NSPoint top=_fitted ? NSMakePoint(NSMidX(w.frame),NSMaxY(w.frame)) : NSMakePoint(_anchor.x,_anchor.y+16);
    if (fill) top=NSMakePoint(NSMidX(area),NSMidY(area)+size.height/2);
    w.contentMinSize=NSMakeSize(MIN(140,size.width),MIN(90,size.height));
    w.contentAspectRatio=NSMakeSize(pixels.width/pixels.height,1);
    NSRect frame=placedFrame(area,size,top,screen.backingScaleFactor);
    if (!_fitted && floatWindows.count>1) {
        NSMutableArray<NSValue *> *occupied=[NSMutableArray array];
        for (NSWindow *other in floatWindows.allValues) {
            if (other!=w && other.visible && NSIntersectsRect(area,other.frame))
                [occupied addObject:[NSValue valueWithRect:other.frame]];
        }
        frame=cascadeFrame(area,frame,occupied);
    }
    [w setFrame:frame display:YES];
}

- (void)sizeOriginal:(id)sender {
    if (!_image && !_video) return;
    [self disarm];
    [self place:_pixels fill:NO];
}
- (void)sizeToScreen:(id)sender {
    if (!_image && !_video) return;
    [self disarm];
    [self place:_pixels fill:YES];
}
- (void)togglePin:(id)sender {
    [self disarm];
    self.window.level=self.window.level==NSFloatingWindowLevel ? NSNormalWindowLevel : NSFloatingWindowLevel;
}
- (void)endPreview:(id)sender { [self.window close]; }

- (void)setGameKeys:(BOOL)on {
    _canGameKeys=YES;
    if (_gameKeys==on) return;
    [self disarm];
    _gameKeys=on;
    if (_fitted) [self tip:on ? @"游戏按键已开启，点击游戏画面后操作" : @"已切回文字输入，点击输入框后打字" warning:NO];
}
- (void)toggleGameKeys:(id)sender { [self setGameKeys:!_gameKeys]; }

- (void)options:(NSEvent *)event {
    [self disarm];
    NSMenu *menu=[[[NSMenu alloc] initWithTitle:@"窗口"] autorelease];
    menu.autoenablesItems=NO;
    NSMenuItem *original=[menu addItemWithTitle:@"原始像素大小" action:@selector(sizeOriginal:) keyEquivalent:@"0"];
    NSMenuItem *fit=[menu addItemWithTitle:@"适应屏幕" action:@selector(sizeToScreen:) keyEquivalent:@""];
    original.enabled=fit.enabled=(_image!=NULL || _video!=nil);
    original.target=fit.target=self;
    if (_canGameKeys) {
        NSMenuItem *keys=[menu addItemWithTitle:@"游戏按键" action:@selector(toggleGameKeys:) keyEquivalent:@""];
        keys.target=self;
        keys.state=_gameKeys ? NSControlStateValueOn : NSControlStateValueOff;
    }
    NSMenuItem *pin=[menu addItemWithTitle:@"置顶" action:@selector(togglePin:) keyEquivalent:@""];
    pin.target=self;
    pin.state=self.window.level==NSFloatingWindowLevel ? NSControlStateValueOn : NSControlStateValueOff;
    [menu addItem:NSMenuItem.separatorItem];
    [menu addItemWithTitle:@"关闭浮窗" action:@selector(endPreview:) keyEquivalent:@"w"].target=self;
    [NSMenu popUpContextMenu:menu withEvent:event forView:self];
}

- (void)showImage:(CGImageRef)image size:(NSSize)size revision:(unsigned long long)revision
           status:(NSString *)status surface:(Class)surface sample:(void *)sample {
    BOOL live=image || sample;
    BOOL resized=live && !NSEqualSizes(size,_pixels);
    BOOL changed=revision!=_revision;
    BOOL warn=live && status.length && (changed || ![_status isEqualToString:status]);
    if (!live || changed || resized) [self disarm];
    if (sample && !_video) {
        // Keep the labels and button in the same layer tree as the video.
        self.wantsLayer=YES;
        _video=[[[surface alloc] initWithFrame:self.bounds] autorelease];
        _video.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;
        _video.wantsLayer=YES;
        [self addSubview:_video positioned:NSWindowBelow relativeTo:_closeButton];
        _labels=[[[OmniVideoLabels alloc] initWithFrame:self.bounds] autorelease];
        _labels.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;
        _labels.wantsLayer=YES;
        [self addSubview:_labels positioned:NSWindowBelow relativeTo:_closeButton];
        self.needsDisplay=YES;
    } else if (!sample && _video) {
        [_video removeFromSuperview];
        [_labels removeFromSuperview];
        _video=nil;
        _labels=nil;
    }
    if (sample) [_video submitSample:sample];
    if (_image) CGImageRelease(_image);
    _image = image ? CGImageRetain(image) : NULL;
    _revision = revision;
    [_status release];
    _status = [status copy];
    // A transient pause clears pixels, but remember geometry so a resumed
    // stream does not undo the user's manual sizing or move the window.
    if (live && (!_fitted || resized)) {
        _pixels = size;
        [self place:size fill:NO];
        if (!_fitted) [self tip:_gameKeys ? @"点击画面启用游戏按键   ·   ⌥ 右键切换文字输入" : @"移到顶部可关闭浮窗   ·   ⌥ 拖动   ·   ⌥ 右键打开选项" warning:NO];
        _fitted = YES;
    }
    if (warn && !_armed) [self tip:status warning:YES];
    if (!sample) self.needsDisplay=YES;
}

- (BOOL)isOpaque { return YES; }
- (NSRect)imageRect { return self.bounds; }

- (NSRect)compositionRect {
    CGFloat w = MIN(NSWidth(self.bounds)-16, MAX(56, [_marked sizeWithAttributes:@{
        NSFontAttributeName:[NSFont systemFontOfSize:14]}].width+24));
    CGFloat x = MAX(8, MIN(_insertion.x, NSWidth(self.bounds)-w-8));
    CGFloat y = MAX(6, MIN(_insertion.y+8, NSHeight(self.bounds)-36));
    return NSMakeRect(x, y, w, 30);
}

- (void)drawRect:(NSRect)dirty {
    CGFloat w = NSWidth(self.bounds);
    [rgb(17,26,37) setFill];
    NSRectFill(self.bounds);
    if (_image) {
        CGContextRef ctx = NSGraphicsContext.currentContext.CGContext;
        NSSize physical=[self convertRectToBacking:self.imageRect].size;
        BOOL exact=lround(physical.width)==CGImageGetWidth(_image) && lround(physical.height)==CGImageGetHeight(_image);
        CGContextSetInterpolationQuality(ctx,exact ? kCGInterpolationNone : kCGInterpolationHigh);
        CGContextDrawImage(ctx, self.imageRect, _image);
    } else if (!_video) {
        label(_status, NSMakeRect(18,NSHeight(self.bounds)/2-14,w-36,28),
              rgb(213,227,241),14,NO,YES);
    }
    if (!_video) [self drawLabels];
}

- (void)drawLabels {
    CGFloat w = NSWidth(self.bounds);
    if ((_image || _video) && !_armed && _tip.length && w>48 && NSHeight(self.bounds)>48) {
        CGFloat width=MIN(w-20,ceil([_tip sizeWithAttributes:@{NSFontAttributeName:[NSFont systemFontOfSize:13]}].width)+32);
        NSRect box=NSMakeRect(floor((w-width)/2),12,width,32);
        [[rgb(17,26,37) colorWithAlphaComponent:.91] setFill];
        [[NSBezierPath bezierPathWithRoundedRect:box xRadius:9 yRadius:9] fill];
        label(_tip,NSInsetRect(box,10,7),_warning ? rgb(255,207,133) : NSColor.whiteColor,13,NO,YES);
    }
    if (_armed && _marked.length && w>32) {
        NSRect box = self.compositionRect;
        [rgb(41,92,153) setFill];
        [[NSBezierPath bezierPathWithRoundedRect:box xRadius:7 yRadius:7] fill];
        label(_marked, NSInsetRect(box,9,4),NSColor.whiteColor,14,NO,NO);
    }
}

- (BOOL)acceptsFirstResponder { return YES; }
- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }
- (BOOL)ready {
    return (_image || _video) && self.window.isKeyWindow && NSApp.isActive && !omniSuspended();
}
- (void)disarm {
    if (_tip) [self clearTip];
    [_topDown release];
    _topDown=nil;
    BOOL release = _armed || _pressed >= 0;
    _armed = NO;
    _pressed = -1;
    _hoverTime = 0;
    if (_marked.length) {
        [self.inputContext discardMarkedText];
        [self unmarkText];
    }
    if (release) omniFloatInput(_token,_revision,FloatRelease,0,0,0,0,0,0,NULL);
    [self refreshLabels];
}
- (void)deactivate:(NSNotification *)note { [self disarm]; }
- (BOOL)resignFirstResponder { [self disarm]; return [super resignFirstResponder]; }
- (void)windowDidBecomeKey:(NSNotification *)note { omniFloatKey(_token,1); }
- (void)windowDidResignKey:(NSNotification *)note {
    omniFloatKey(_token,0);
    [self disarm];
}
- (void)windowWillMiniaturize:(NSNotification *)note { [self disarm]; }
- (void)windowWillMove:(NSNotification *)note { [self disarm]; }
- (void)windowWillStartLiveResize:(NSNotification *)note { [self disarm]; }
- (void)windowWillClose:(NSNotification *)note {
    omniFloatKey(_token,0);
    [self disarm];
    omniFloatInput(_token, _revision, FloatClose, 0,0,0,0,0,0,NULL);
    NSWindow *w = note.object;
    w.delegate = nil;
    if (floatWindows[@(_token)]==w) {
        // Removing the registry's strong reference must not destroy the
        // delegate during this close notification.
        [[w retain] autorelease];
        [floatWindows removeObjectForKey:@(_token)];
    }
}

static int modifiers(NSEvent *event) {
    NSEventModifierFlags f = event.modifierFlags;
    return ((f & NSEventModifierFlagShift) ? 1 : 0) |
           ((f & (NSEventModifierFlagCommand|NSEventModifierFlagControl)) ? 2 : 0) |
           ((f & NSEventModifierFlagOption) ? 4 : 0);
}

- (void)pointer:(NSEvent *)event kind:(int)kind code:(int)code {
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    // Keep passive movement, scrolling and secondary clicks on the local
    // button out of the remote app. A drag started in the app still owns
    // its matching up event even if the pointer crosses the button.
    if (_pressed<0 && NSPointInRect(p,_closeButton.frame)) return;
    NSRect image = self.imageRect;
    if (![self ready] || NSIsEmptyRect(image)) { [self disarm]; return; }
    if (!_armed && (kind==FloatHover || kind==FloatWheel)) return;
    if (kind == FloatDown) {
        // Shooting or aiming must not lift movement keys. A new non-game
        // click still terminates the previous text composition.
        if (!_gameKeys || !_armed) [self disarm];
        else if (_pressed>=0) return;
        if (!NSPointInRect(p,image) || ![self.window makeFirstResponder:self]) return;
        _pressed=code;
        _buttonMods=modifiers(event)&3;
        _insertion=p;
    } else if (kind==FloatDrag || kind==FloatUp) {
        if (_pressed!=code) return;
        _insertion=p;
    } else if (_pressed>=0 || !NSPointInRect(p,image)) return;

    NSPoint xy = clientPoint(image,_pixels,p);
    int dx=0,dy=0;
    if (kind==FloatHover) {
        if (_hoverTime && (event.timestamp-_hoverTime < 1./60. || NSEqualPoints(_lastHover,xy))) return;
        _lastHover=xy;
        _hoverTime=event.timestamp;
    } else if (kind==FloatWheel) {
        CGFloat scale = event.hasPreciseScrollingDeltas ? 1 : 40;
        dx = (int)round(MAX(-32767, MIN(32767, event.scrollingDeltaX * scale)));
        dy = (int)round(MAX(-32767, MIN(32767, event.scrollingDeltaY * scale)));
        if (!dx && !dy) return;
    }
    int mods = _pressed>=0 ? _buttonMods : (kind==FloatWheel ? modifiers(event)&3 : 0);
    int sendKind=(_gameKeys && kind==FloatDown) ? FloatGameMouseDown : kind;
    if (!omniFloatInput(_token,_revision,sendKind,xy.x,xy.y,code,_gameKeys ? 0 : mods,dx,dy,NULL)) {
        if (kind!=FloatHover) [self disarm];
        return;
    }
    if (kind==FloatDown && _gameKeys && code==0) _armed=YES;
    if (kind==FloatUp) {
        _pressed=-1;
        _armed=(code==0 || (_gameKeys && _armed)) && NSPointInRect(p,image);
        if (!_armed) omniFloatInput(_token,_revision,FloatRelease,0,0,0,0,0,0,NULL);
        [self refreshLabels];
    }
}
- (BOOL)mouseDownCanMoveWindow { return NO; }
- (void)mouseDown:(NSEvent *)e {
    // The top strip is still part of the original app. Wait for the drag
    // threshold before deciding whether to deliver a click to Windows.
    NSPoint p=[self convertPoint:e.locationInWindow fromView:nil];
    // Also consume a click during the first few milliseconds of fade-in,
    // when NSView can still exclude the button from hit testing.
    if (NSPointInRect(p,_closeButton.frame)) {
        if (_showClose) [self endPreview:nil];
        else [self revealClose:YES];
    } else if (e.modifierFlags & NSEventModifierFlagOption) {
        [self disarm];
        [self.window performWindowDragWithEvent:e];
    } else if (inMoveStrip(self.bounds,p)) {
        [self disarm];
        _topDown=[e retain];
    } else [self pointer:e kind:FloatDown code:0];
}
- (void)mouseDragged:(NSEvent *)e {
    if (!_topDown) { [self pointer:e kind:FloatDrag code:0]; return; }
    if (!movedBeyondClick(_topDown.locationInWindow,e.locationInWindow)) return;
    NSEvent *down=[_topDown autorelease];
    _topDown=nil;
    [self.window performWindowDragWithEvent:down];
}
- (void)mouseUp:(NSEvent *)e {
    if (_topDown) {
        NSEvent *down=[_topDown autorelease];
        _topDown=nil;
        if (movedBeyondClick(down.locationInWindow,e.locationInWindow)) return;
        [self pointer:down kind:FloatDown code:0];
    }
    [self pointer:e kind:FloatUp code:0];
}
- (void)rightMouseDown:(NSEvent *)e {
    if (e.modifierFlags & NSEventModifierFlagOption) { [self options:e]; return; }
    [self pointer:e kind:FloatDown code:1];
}
- (void)rightMouseDragged:(NSEvent *)e { [self pointer:e kind:FloatDrag code:1]; }
- (void)rightMouseUp:(NSEvent *)e { [self pointer:e kind:FloatUp code:1]; }
- (void)scrollWheel:(NSEvent *)e { [self pointer:e kind:FloatWheel code:0]; }
- (void)mouseMoved:(NSEvent *)e {
    // A resize can replace the tracking area underneath a stationary mouse.
    NSPoint p=[self convertPoint:e.locationInWindow fromView:nil];
    [self revealClose:NSPointInRect(p,revealRegion(self.bounds))];
    [self pointer:e kind:FloatHover code:0];
}

- (BOOL)handleGameEvent:(NSEvent *)e {
    if (!_gameKeys || !_armed || self.window.firstResponder!=self) return NO;
    if (![self ready]) { [self disarm]; return NO; }
    NSEventModifierFlags flags=e.modifierFlags;
    int code=e.keyCode;
    // Leave macOS shortcuts, local window gestures and emergency release
    // outside the game. Do not leave a key held if Command absorbs its up.
    if (flags & NSEventModifierFlagCommand) { [self disarm]; return NO; }
    BOOL down=e.type==NSEventTypeKeyDown;
    if (e.type==NSEventTypeFlagsChanged) {
        if (code!=56 && code!=60 && code!=59 && code!=62) return NO;
        down=omniModifierDown(code,flags);
    } else if (down) {
        if (code==53 && (flags & NSEventModifierFlagControl)) { [self disarm]; return YES; }
        if (e.isARepeat || (flags & NSEventModifierFlagOption)) return YES;
    }
    if (!omniFloatInput(_token,_revision,down ? FloatGameKeyDown : FloatGameKeyUp,
                        0,0,code,0,0,0,NULL)) [self disarm];
    return YES;
}

// The input context owns marked text. Only committed strings go over the
// connection. A Return used to commit a candidate must not send a second
// Return to the remote conversation.
- (BOOL)forwardKey:(NSEvent *)event {
    if (!_armed || ![self ready] || _marked.length || self.window.firstResponder!=self) return NO;
    int code=event.keyCode, mods=modifiers(event);
    if ((mods&4) || (code==53 && (mods&2))) return NO;
    switch (code) {
        case 36: case 48: case 51: case 53: case 76: case 115: case 116: case 117:
        case 119: case 121: case 123: case 124: case 125: case 126:
            break;
        case 0: case 1: case 3: case 6: case 7: case 8: case 9: case 16: case 11:
        case 34: case 32: case 45: case 31: case 35: case 13: case 15: case 17: case 37:
            if (!(mods&2)) return NO;
            // Cmd-W closes only this Mac view. Ctrl-W still targets Windows.
            if (code==13 && (event.modifierFlags & NSEventModifierFlagCommand)) return NO;
            break;
        default: return NO;
    }
    if (event.isARepeat && (code==36 || code==76)) return YES;
    if (!omniFloatInput(_token,_revision,FloatKey,0,0,code,mods,0,0,NULL)) [self disarm];
    return YES;
}
- (BOOL)performKeyEquivalent:(NSEvent *)event {
    NSEventModifierFlags mask=NSEventModifierFlagCommand|NSEventModifierFlagControl|NSEventModifierFlagShift|NSEventModifierFlagOption;
    if (self.window.isKeyWindow && (event.modifierFlags & mask)==NSEventModifierFlagCommand) {
        if (event.keyCode==13) { [self.window close]; return YES; }
        if (event.keyCode==29 || event.keyCode==82) { [self sizeOriginal:nil]; return YES; }
    }
    if (!_gameKeys && (modifiers(event)&2) && [self forwardKey:event]) return YES;
    return [super performKeyEquivalent:event];
}
- (void)keyDown:(NSEvent *)event {
    if (_gameKeys || !_armed || ![self ready] || [self forwardKey:event]) return;
    if (!(modifiers(event)&2)) [self interpretKeyEvents:@[event]];
}
- (void)doCommandBySelector:(SEL)command {
    // Editing keys outside composition have already been processed above.
}
- (void)insertText:(id)input replacementRange:(NSRange)range {
    [self unmarkText];
    NSString *s=plainText(input);
    if (_gameKeys || !_armed || ![self ready] || self.window.firstResponder!=self || !s.length) return;
    NSUInteger n=[s lengthOfBytesUsingEncoding:NSUTF8StringEncoding];
    const char *text=s.UTF8String;
    if (!text || n>4096 || n!=strlen(text) ||
        !omniFloatInput(_token,_revision,FloatText,0,0,0,0,0,0,(char *)text)) [self disarm];
}
- (void)setMarkedText:(id)input selectedRange:(NSRange)selection replacementRange:(NSRange)range {
    if (_gameKeys || !_armed || ![self ready]) return;
    NSString *s=[plainText(input) copy];
    [_marked release];
    _marked=s;
    _selection.location=MIN(selection.location,s.length);
    _selection.length=MIN(selection.length,s.length-_selection.location);
    [self refreshLabels];
}
- (void)unmarkText {
    [_marked release];
    _marked=nil;
    _selection=NSMakeRange(0,0);
    [self refreshLabels];
}
- (BOOL)hasMarkedText { return _marked.length!=0; }
- (NSRange)markedRange { return NSMakeRange(_marked.length ? 0 : NSNotFound, _marked.length); }
- (NSRange)selectedRange { return _selection; }
- (NSArray *)validAttributesForMarkedText { return @[]; }
- (NSAttributedString *)attributedSubstringForProposedRange:(NSRange)range actualRange:(NSRangePointer)actual {
    if (range.location>=_marked.length) return nil;
    range.length=MIN(range.length,_marked.length-range.location);
    if (actual) *actual=range;
    return [[[NSAttributedString alloc] initWithString:[_marked substringWithRange:range]] autorelease];
}
- (NSRect)firstRectForCharacterRange:(NSRange)range actualRange:(NSRangePointer)actual {
    if (actual) *actual=NSMakeRange(0,_marked.length);
    return [self.window convertRectToScreen:[self convertRect:self.compositionRect toView:nil]];
}
- (NSUInteger)characterIndexForPoint:(NSPoint)point { return NSNotFound; }
- (NSInteger)windowLevel { return self.window.level; }
@end

bool omniFloatVisible(void) { return floatWindows.count>0; }

static void raiseFloat(NSWindow *w) {
    if (!w) return;
    if (w.miniaturized) [w deminiaturize:nil];
    [w makeFirstResponder:w.contentView];
    if (@available(macOS 14.0, *)) [NSApp activate];
    else [NSApp activateIgnoringOtherApps:YES];
    [w makeKeyAndOrderFront:nil];
}

void omniFloatGameKeys(unsigned long long token, bool on) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [(OmniFloatView *)floatWindows[@(token)].contentView setGameKeys:on];
    });
}

void omniFloatRaise(unsigned long long token) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSWindow *w=floatWindows[@(token)];
        [(OmniFloatView *)w.contentView disarm];
        raiseFloat(w);
    });
}

void omniFloatOpen(unsigned long long token, const char *title, int x, int y) {
    @autoreleasepool {
        NSString *name=[NSString stringWithUTF8String:title];
        dispatch_async(dispatch_get_main_queue(), ^{
            if (!floatWindows) floatWindows=[[NSMutableDictionary alloc] init];
            if (floatWindows[@(token)]) return;
            NSPoint anchor=NSMakePoint(x, NSMaxY(NSScreen.screens.firstObject.frame)-y);
            OmniFloatView *view=[[[OmniFloatView alloc] initAt:anchor token:token] autorelease];
            NSWindow *w=[[OmniFloatWindow alloc] initWithContentRect:view.bounds styleMask:floatStyle
                                                     backing:NSBackingStoreBuffered defer:NO];
            floatWindows[@(token)]=w;
            [w release]; // retained by floatWindows until windowWillClose:
            w.releasedWhenClosed=NO;
            w.restorable=NO;
            w.tabbingMode=NSWindowTabbingModeDisallowed;
            w.hasShadow=YES;
            w.backgroundColor=rgb(17,26,37);
            w.appearance=[NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
            w.title=name.length ? [@"Windows  ·  " stringByAppendingString:name] : @"Windows  ·  OmniKVM";
            w.level=NSFloatingWindowLevel;
            w.acceptsMouseMovedEvents=YES;
            w.contentView=view;
            [view place:NSMakeSize(680,405) fill:NO];
            w.delegate=view;
            raiseFloat(w);
        });
    }
}

void omniFloatClose(unsigned long long token) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [floatWindows[@(token)] close];
    });
}

// ImageIO decodes on the rendering worker. Its provider can live past
// this call, so copy the encoded pixels before returning to Go.
static CGImageRef createWindowImage(const void *encoded, size_t length) {
    if (!encoded || !length) return NULL;
    NSData *data=[NSData dataWithBytes:encoded length:length];
    CGImageSourceRef src=CGImageSourceCreateWithData((CFDataRef)data,NULL);
    if (!src) return NULL;
    CGImageRef image=NULL;
    CFStringRef type=CGImageSourceGetType(src);
    if (type && (CFEqual(type,CFSTR("public.png")) || CFEqual(type,CFSTR("public.jpeg"))) &&
        CGImageSourceGetStatus(src)==kCGImageStatusComplete && CGImageSourceGetCount(src)==1) {
        NSDictionary *options=@{(id)kCGImageSourceShouldCacheImmediately:@YES};
        image=CGImageSourceCreateImageAtIndex(src,0,(CFDictionaryRef)options);
    }
    CFRelease(src);
    return image;
}

void omniFloatPresent(unsigned long long token, unsigned long long revision,
                      int w, int h, const void *encoded, size_t length, const char *status) {
    @autoreleasepool {
        CGImageRef image=revision && w>0 && h>0 ? createWindowImage(encoded,length) : NULL;
        NSString *message=[NSString stringWithUTF8String:status];
        if (!image && (length || !message.length)) message=@"暂时无法显示窗口画面";
        dispatch_async(dispatch_get_main_queue(), ^{
            NSWindow *target=floatWindows[@(token)];
            if (target) {
                OmniFloatView *view=(OmniFloatView *)target.contentView;
                [view showImage:image size:NSMakeSize(w,h) revision:revision status:message surface:Nil sample:NULL];
            }
            if (image) CGImageRelease(image);
            omniFloatDrawn(token);
        });
    }
}

// Called on the main queue by the VideoToolbox bridge after decoding. Keeping
// the AVFoundation surface separate allows standalone geometry tests to link.
void omniFloatShowVideo(unsigned long long token, unsigned long long revision, NSSize size,
                        Class surfaceClass, void *sample, NSString *hint) {
    OmniFloatView *view=(OmniFloatView *)floatWindows[@(token)].contentView;
    [view showImage:NULL size:size revision:revision status:hint surface:surfaceClass sample:sample];
}
