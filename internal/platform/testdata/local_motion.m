// Standalone callback regression test. No event tap is installed and all
// input and pointer APIs exercised below are fake.
// From internal/platform:
// clang -fblocks -framework AppKit -framework Carbon -framework ApplicationServices \
//   -framework CoreGraphics -framework Foundation testdata/local_motion.m -o /tmp/omni-motion-test
#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Carbon/Carbon.h>
#include <assert.h>

static CGPoint pos;
static int64_t deltaX, deltaY, keycode;
static CGEventFlags mockFlags;
static int events, returns, hides, shows, associates, emergencies;
static bool handoff, consume;
static int gotDX, gotDY;

static int64_t readField(CGEventField field) {
    switch (field) {
        case kCGMouseEventDeltaX: return deltaX;
        case kCGMouseEventDeltaY: return deltaY;
        case kCGKeyboardEventKeycode: return keycode;
        default: return 0;
    }
}

#define CGEventGetIntegerValueField(event, field) readField(field)
#define CGEventGetFlags(event) mockFlags
#define CGEventGetLocation(event) pos
#define CGDisplayHideCursor(display) (++hides, kCGErrorSuccess)
#define CGDisplayShowCursor(display) (++shows, kCGErrorSuccess)
#define CGWarpMouseCursorPosition(location) (++returns, kCGErrorSuccess)
#define CGAssociateMouseAndMouseCursorPosition(x) ((void)++associates)
#include "../input_darwin.m"

int omniCaptured(int kind, int x, int y, int dx, int dy, int code, int down, int repeat) {
    events++;
    gotDX = dx;
    gotDY = dy;
    if (kind == OmniEmergency) {
        emergencies++;
        omniRemote(false, 103, 42);
    }
    if (handoff && kind == OmniMove) omniRemote(!remoteActive, 103, 42);
    return consume;
}

int main(void) {
    captureEnabled = true;
    CGEventRef event = (CGEventRef)&events;
    // A local seam crosses from negative to positive native coordinates.
    // Even a stale router response cannot consume it without a handoff.
    pos = CGPointMake(4, 32);
    deltaX = 8;
    assert(tapCallback(NULL, kCGEventMouseMoved, event, NULL) == event);
    assert(gotDX == 8 && gotDY == 0 && events == 1);
    consume = true;
    assert(tapCallback(NULL, kCGEventMouseMoved, event, NULL) == event);
    assert(!returns && !hides && !shows && !associates);
    mockFlags = kCGEventFlagMaskControl | kCGEventFlagMaskAlternate;
    keycode = 53;
    assert(tapCallback(NULL, kCGEventKeyDown, event, NULL) == event);
    assert(tapCallback(NULL, kCGEventKeyUp, event, NULL) == event);
    assert(!emergencies);

    // Only a genuine return may reposition the local pointer.
    handoff = true;
    assert(!tapCallback(NULL, kCGEventMouseMoved, event, NULL) && remoteActive);
    assert(hides == 1 && associates == 1 && !returns && !shows);
    assert(!tapCallback(NULL, kCGEventMouseMoved, event, NULL) && !remoteActive);
    assert(returns == 1 && shows == 1 && associates == 2);
    handoff = false;
    pos = CGPointMake(102, 46);
    deltaX = 905;
    deltaY = 415;
    assert(tapCallback(NULL, kCGEventMouseMoved, event, NULL) == event);
    assert(gotDX == -1 && gotDY == 4 && !rebaseNextMove && returns == 1);

    // The emergency chord still returns home while controlling a peer.
    handoff = true;
    assert(!tapCallback(NULL, kCGEventMouseMoved, event, NULL) && remoteActive);
    assert(!tapCallback(NULL, kCGEventKeyDown, event, NULL) && !remoteActive);
    assert(!tapCallback(NULL, kCGEventKeyUp, event, NULL));
    assert(emergencies == 1 && returns == 2 && hides == 2 && shows == 2);
    omniRemote(false, 0, 0);
    assert(returns == 2 && associates == 4);
    return 0;
}
