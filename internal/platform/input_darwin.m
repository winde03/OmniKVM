#import <AppKit/AppKit.h>
#import <Carbon/Carbon.h>
#import <ApplicationServices/ApplicationServices.h>
#import <IOKit/hidsystem/IOLLEvent.h>
#include <dlfcn.h>
#include <pthread.h>
#include <stdatomic.h>
#include <math.h>
#include "native_darwin.h"

// Quartz coordinates are logical points, top-left at (0,0) on the main
// display. Avoid NSScreen's flipped axes and Retina backing pixels.
int omniDisplays(OmniDisplay *out, int cap) {
    CGDirectDisplayID displays[32];
    uint32_t count = 0;
    if (CGGetActiveDisplayList(32, displays, &count) != kCGErrorSuccess) return 0;
    int n = 0;
    for (unsigned i = 0; i < count && n < cap; i++) {
        CGDirectDisplayID id = displays[i];
        if (CGDisplayMirrorsDisplay(id) != kCGNullDirectDisplay) continue;
        CGRect frame = CGDisplayBounds(id);
        if (CGRectIsEmpty(frame)) continue;
        OmniDisplay *entry = &out[n++];
        entry->x = (int)frame.origin.x;
        entry->y = (int)frame.origin.y;
        entry->w = (int)frame.size.width;
        entry->h = (int)frame.size.height;
        entry->rotation = ((int)round(CGDisplayRotation(id)) % 360 + 360) % 360;
        entry->builtIn = CGDisplayIsBuiltin(id);
        CFUUIDRef uuid = CGDisplayCreateUUIDFromDisplayID(id);
        if (uuid) {
            CFStringRef str = CFUUIDCreateString(NULL, uuid);
            if (str) {
                CFStringGetCString(str, entry->id, sizeof entry->id, kCFStringEncodingASCII);
                CFRelease(str);
            }
            CFRelease(uuid);
        }
        // Some identical displays have the same EDID and no serial number.
        for (int j = 0; j < n-1; j++) {
            if (!strcmp(entry->id, out[j].id)) entry->id[0] = 0;
        }
        if (!entry->id[0]) snprintf(entry->id, sizeof entry->id, "cg-%u", id);
    }
    return n;
}

// Recheck at startup and on low-rate operations in case we missed a sleep
// or login-window notification. Never query WindowServer on the motion path.
bool omniUnlocked(void) {
    if (omniSuspended()) return false;
    CFDictionaryRef state = CGSessionCopyCurrentDictionary();
    if (!state) return false;
    bool allowed = CFDictionaryGetValue(state, kCGSessionOnConsoleKey) != kCFBooleanFalse &&
                   CFDictionaryGetValue(state, kCGSessionLoginDoneKey) != kCFBooleanFalse &&
                   CFDictionaryGetValue(state, CFSTR("CGSSessionScreenIsLocked")) != kCFBooleanTrue;
    CFRelease(state);
    return allowed;
}

// The host uses an active (default) Quartz tap. Accessibility already
// grants event control. Quartz may also grant the narrower PostEvent
// capability on its own. Listen-only access is neither required in
// addition to those grants nor sufficient by itself.
bool omniControlAllowed(void) {
    @autoreleasepool {
        return AXIsProcessTrusted() || CGPreflightPostEventAccess();
    }
}

// These actions are requested by the local control panel only. Always
// reveal the running bundle, even if another copy has the same name.
void omniRequestAccess(bool reveal) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSWorkspace *workspace = NSWorkspace.sharedWorkspace;
        if (reveal) {
            [workspace activateFileViewerSelectingURLs:@[NSBundle.mainBundle.bundleURL]];
            return;
        }
        if (!omniUnlocked() || omniControlAllowed()) return;
        // Opening the Settings URL alone doesn't request control for this
        // signed process. Ask Quartz first, only for a user-initiated action.
        // A previous denial can suppress the dialog. In that case, show
        // the system pane where the user can change that decision.
        if (CGRequestPostEventAccess() || omniControlAllowed()) return;
        NSURL *url = [NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"];
        if (![workspace openURL:url]) {
            [workspace openURL:[NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security"]];
        }
    });
}

static const int64_t kOurMarker = 0x4f4d4e494b564d31LL;
static atomic_bool captureEnabled, remoteActive, secureInput, tapFailed;
static atomic_uint suspended;
static pthread_mutex_t cursorLock = PTHREAD_MUTEX_INITIALIZER;
static bool hidden;
static atomic_bool rebaseNextMove;
static CGPoint returnPoint;
static dispatch_source_t idleWatch;
static uint32_t idleActivity;
static CFMachPortRef eventTap; // accessed only on the tap thread

bool omniCaptureFailed(void) { return captureEnabled && tapFailed; }
bool omniSuspended(void) { return atomic_load(&suspended) != 0; }

// CGDisplayHideCursor can silently have no effect while another app is
// active. Opt our own WindowServer connection into background cursor updates
// where supported. These optional symbols are private; if either is absent
// or the request fails we still use the public hide/show pair below.
static void prepareCursor(void) {
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        int (*connection)(void) = dlsym(RTLD_DEFAULT, "CGSMainConnectionID");
        CGError (*setProperty)(int, int, CFStringRef, CFTypeRef) =
            dlsym(RTLD_DEFAULT, "CGSSetConnectionProperty");
        if (!connection || !setProperty) return;
        int cid = connection();
        if (cid > 0) setProperty(cid, cid, CFSTR("SetsCursorInBackground"), kCFBooleanTrue);
    });
}

// Both roles share one reference-counted Quartz hide. Guard every transition
// with cursorLock, including suspension and the receiver's local takeover.
static void hideCursor(void) {
    if (!hidden) hidden = CGDisplayHideCursor(kCGDirectMainDisplay) == kCGErrorSuccess;
}

static void showCursor(void) {
    if (hidden && CGDisplayShowCursor(kCGDirectMainDisplay) == kCGErrorSuccess) hidden = false;
}

// Observe only hardware activity counts, never coordinates, key presses or
// the receiver's private synthetic event source. No client event tap needed.
static uint32_t mouseActivity(void) {
    const CGEventSourceStateID hid = kCGEventSourceStateHIDSystemState;
    return CGEventSourceCounterForEventType(hid, kCGEventMouseMoved) +
           CGEventSourceCounterForEventType(hid, kCGEventLeftMouseDown) +
           CGEventSourceCounterForEventType(hid, kCGEventRightMouseDown) +
           CGEventSourceCounterForEventType(hid, kCGEventOtherMouseDown) +
           CGEventSourceCounterForEventType(hid, kCGEventScrollWheel);
}

static void stopIdleWatch(void) {
    if (idleWatch) {
        dispatch_source_cancel(idleWatch);
        dispatch_release(idleWatch);
        idleWatch = NULL;
    }
    if (!remoteActive) showCursor();
}

void omniIdleCursor(bool idle) {
    if (idle) prepareCursor();
    pthread_mutex_lock(&cursorLock);
    if (!idle || captureEnabled || omniSuspended()) {
        stopIdleWatch();
    } else if (!idleWatch && !remoteActive) {
        idleWatch = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0,
                                           dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0));
        if (idleWatch) {
            idleActivity = mouseActivity();
            hideCursor();
            dispatch_source_set_event_handler(idleWatch, ^{
                pthread_mutex_lock(&cursorLock);
                if (idleWatch && mouseActivity() != idleActivity) stopIdleWatch();
                pthread_mutex_unlock(&cursorLock);
            });
            uint64_t period = 32 * NSEC_PER_MSEC;
            dispatch_source_set_timer(idleWatch, dispatch_time(DISPATCH_TIME_NOW, period),
                                      period, 4 * NSEC_PER_MSEC);
            dispatch_resume(idleWatch);
        }
    }
    pthread_mutex_unlock(&cursorLock);
}

void omniRemote(bool on, int x, int y) {
    // Can be called from the tap AND from a Go disconnect watchdog. Never
    // dispatch_sync to the tap or main queue while the router is locked.
    pthread_mutex_lock(&cursorLock);
    if (on && !remoteActive && captureEnabled && !omniSuspended()) {
        hideCursor();
        CGAssociateMouseAndMouseCursorPosition(false);
        remoteActive = true;
    } else if (!on && remoteActive) {
        remoteActive = false;
        // Only a return from another computer may reposition this cursor.
        // Reassociate after positioning, without waiting on the main queue.
        returnPoint = CGPointMake(x, y);
        rebaseNextMove = CGWarpMouseCursorPosition(returnPoint) == kCGErrorSuccess;
        CGAssociateMouseAndMouseCursorPosition(true);
        showCursor();
    }
    pthread_mutex_unlock(&cursorLock);
}

static void emergency(void) {
    omniCaptured(OmniEmergency, 0, 0, 0, 0, 0, 0, 0);
    if (remoteActive) omniRemote(false, 32, 32);
}

// IsSecureEventInputEnabled must run on the main thread. Secure Input can
// prevent even the emergency hotkey reaching a tap, so return the cursor if
// a password prompt or secure terminal takes focus on the host.
void omniMonitorSecureInput(void) {
    bool secure = captureEnabled && IsSecureEventInputEnabled();
    if (atomic_exchange(&secureInput, secure) != secure && secure) emergency();
}

void omniSuspend(unsigned reason, bool on) {
    if (on) {
        atomic_fetch_or(&suspended, reason);
        if (captureEnabled || remoteActive) emergency();
        omniIdleCursor(false);
        omniInject(OmniRelease, 0, 0, 0, 0, 0, false, false);
    } else {
        atomic_fetch_and(&suspended, ~reason);
    }
}

static CGEventFlags modifierBits(int code) {
    switch (code) {
        case 54: return kCGEventFlagMaskCommand | NX_DEVICERCMDKEYMASK;
        case 55: return kCGEventFlagMaskCommand | NX_DEVICELCMDKEYMASK;
        case 56: return kCGEventFlagMaskShift | NX_DEVICELSHIFTKEYMASK;
        case 57: return kCGEventFlagMaskAlphaShift;
        case 58: return kCGEventFlagMaskAlternate | NX_DEVICELALTKEYMASK;
        case 59: return kCGEventFlagMaskControl | NX_DEVICELCTLKEYMASK;
        case 60: return kCGEventFlagMaskShift | NX_DEVICERSHIFTKEYMASK;
        case 61: return kCGEventFlagMaskAlternate | NX_DEVICERALTKEYMASK;
        case 62: return kCGEventFlagMaskControl | NX_DEVICERCTLKEYMASK;
        case 63: return kCGEventFlagMaskSecondaryFn;
        default: return 0;
    }
}

bool omniModifierDown(int code, unsigned long long flags) {
    CGEventFlags bits = modifierBits(code);
    // On keyboards that omit per-device flags, fall back to the shared bit.
    CGEventFlags side = bits & 0xffff;
    int opposite = 0;
    switch (code) {
        case 54: opposite=55; break;
        case 55: opposite=54; break;
        case 56: opposite=60; break;
        case 60: opposite=56; break;
        case 58: opposite=61; break;
        case 61: opposite=58; break;
        case 59: opposite=62; break;
        case 62: opposite=59; break;
    }
    if ((side | (modifierBits(opposite) & 0xffff)) & flags) return (side & flags) != 0;
    return (flags & bits) != 0;
}

static CGEventRef tapCallback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *ctx) {
    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        emergency();
        if (captureEnabled && eventTap && !omniSuspended()) CGEventTapEnable(eventTap, true);
        return event;
    }
    if (!captureEnabled || secureInput || omniSuspended() || !event) return event;
    if (CGEventGetIntegerValueField(event, kCGEventSourceUserData) == kOurMarker) return event;

    int kind, code = 0, dx = 0, dy = 0;
    bool down = false, repeat = false;
    static bool escapeHeld = false;
    switch (type) {
        case kCGEventMouseMoved:
        case kCGEventLeftMouseDragged:
        case kCGEventRightMouseDragged:
        case kCGEventOtherMouseDragged:
            kind = OmniMove;
            dx = (int)CGEventGetIntegerValueField(event, kCGMouseEventDeltaX);
            dy = (int)CGEventGetIntegerValueField(event, kCGMouseEventDeltaY);
            break;
        case kCGEventLeftMouseDown:
        case kCGEventLeftMouseUp:
        case kCGEventRightMouseDown:
        case kCGEventRightMouseUp:
        case kCGEventOtherMouseDown:
        case kCGEventOtherMouseUp:
            kind = OmniButton;
            code = (int)CGEventGetIntegerValueField(event, kCGMouseEventButtonNumber);
            down = type == kCGEventLeftMouseDown || type == kCGEventRightMouseDown || type == kCGEventOtherMouseDown;
            break;
        case kCGEventScrollWheel:
            if (!remoteActive) return event;
            kind = OmniWheel;
            dx = (int)CGEventGetIntegerValueField(event, kCGScrollWheelEventPointDeltaAxis2);
            dy = (int)CGEventGetIntegerValueField(event, kCGScrollWheelEventPointDeltaAxis1);
            if (!dx && !dy) {
                dx = 10 * (int)CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis2);
                dy = 10 * (int)CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis1);
            }
            break;
        case kCGEventKeyDown:
        case kCGEventKeyUp:
        case kCGEventFlagsChanged: {
            kind = OmniKey;
            code = (int)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
            CGEventFlags flags = CGEventGetFlags(event);
            if (type == kCGEventFlagsChanged) {
                if (!modifierBits(code)) return event;
                if (code == 57) {
                    // Caps Lock is a toggle on macOS, not a held modifier.
                    if (!remoteActive) return event;
                    omniCaptured(OmniKey, 0, 0, 0, 0, code, true, false);
                    omniCaptured(OmniKey, 0, 0, 0, 0, code, false, false);
                    return NULL;
                }
                down = omniModifierDown(code, flags);
            } else {
                down = type == kCGEventKeyDown;
                repeat = CGEventGetIntegerValueField(event, kCGKeyboardEventAutorepeat) != 0;
                if (code == 53) {
                    if (remoteActive && down && (flags & kCGEventFlagMaskControl) && (flags & kCGEventFlagMaskAlternate)) {
                        if (!repeat) emergency();
                        escapeHeld = true;
                        return NULL;
                    }
                    if (escapeHeld && (!down || repeat)) {
                        if (!down) escapeHeld = false;
                        return NULL;
                    }
                    escapeHeld = false;
                }
                // Ordinary local keystrokes are never handed to the router.
                if (!remoteActive) return event;
            }
            break;
        }
        default: return event;
    }
    CGPoint p = CGEventGetLocation(event);
    if (kind == OmniMove && rebaseNextMove && !remoteActive) {
        // Quartz can include the programmatic jump in the next delta.
        // Derive that one motion from its true origin instead of imposing
        // a cooldown, so reversing direction immediately still works.
        pthread_mutex_lock(&cursorLock);
        if (rebaseNextMove && !remoteActive) {
            dx = (int)(floor(p.x) - returnPoint.x);
            dy = (int)(floor(p.y) - returnPoint.y);
            rebaseNextMove = false;
        }
        pthread_mutex_unlock(&cursorLock);
    }
    bool wasRemote = remoteActive;
    int swallowed = omniCaptured(kind, (int)floor(p.x), (int)floor(p.y),
                                 dx, dy, code, down, repeat);
    // Preserve the original Quartz event unless a handoff actually began
    // or a remote session consumed it (including its final return move).
    return swallowed && (wasRemote || remoteActive) ? NULL : event;
}

static void tapLoop(void) {
    [NSThread currentThread].name = @"OmniKVM Input";
    [NSThread currentThread].qualityOfService = NSQualityOfServiceUserInteractive;
    const CGEventMask mask =
        CGEventMaskBit(kCGEventMouseMoved) | CGEventMaskBit(kCGEventScrollWheel) |
        CGEventMaskBit(kCGEventLeftMouseDragged) | CGEventMaskBit(kCGEventRightMouseDragged) |
        CGEventMaskBit(kCGEventOtherMouseDragged) | CGEventMaskBit(kCGEventLeftMouseDown) |
        CGEventMaskBit(kCGEventLeftMouseUp) | CGEventMaskBit(kCGEventRightMouseDown) |
        CGEventMaskBit(kCGEventRightMouseUp) | CGEventMaskBit(kCGEventOtherMouseDown) |
        CGEventMaskBit(kCGEventOtherMouseUp) | CGEventMaskBit(kCGEventKeyDown) |
        CGEventMaskBit(kCGEventKeyUp) | CGEventMaskBit(kCGEventFlagsChanged);
    CFRunLoopRef loop = CFRunLoopGetCurrent();
    for (;;) {
        @autoreleasepool {
            if (!captureEnabled || !omniUnlocked() || !omniControlAllowed()) {
                [NSThread sleepForTimeInterval:0.25];
                continue;
            }
            eventTap = CGEventTapCreate(kCGSessionEventTap, kCGHeadInsertEventTap,
                kCGEventTapOptionDefault, mask, tapCallback, NULL);
            CFRunLoopSourceRef source = eventTap ? CFMachPortCreateRunLoopSource(NULL, eventTap, 0) : NULL;
            if (source) {
                CFRunLoopAddSource(loop, source, kCFRunLoopDefaultMode);
                CGEventTapEnable(eventTap, true);
                while (captureEnabled && !omniSuspended() && CFMachPortIsValid(eventTap) &&
                        CGEventTapIsEnabled(eventTap)) {
                    tapFailed = false;
                    @autoreleasepool { CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.35, false); }
                }
                if (remoteActive) emergency();
                CGEventTapEnable(eventTap, false);
                CFRunLoopRemoveSource(loop, source, kCFRunLoopDefaultMode);
                CFRelease(source);
            }
            if (eventTap) {
                CFMachPortInvalidate(eventTap);
                CFRelease(eventTap);
                eventTap = NULL;
            }
            // Keep retrying a transient failure while a trusted receiver
            // is ready. A normal stop or lock is not a capture failure.
            if (captureEnabled && !omniSuspended()) {
                tapFailed = true;
                [NSThread sleepForTimeInterval:1];
            }
        }
    }
}

void omniEnable(bool on) {
    if (on) {
        prepareCursor();
        omniIdleCursor(false);
    }
    if (!atomic_exchange(&captureEnabled, on) || !on) tapFailed = false;
    if (!on) {
        if (remoteActive) omniRemote(false, 32, 32);
        rebaseNextMove = false;
        return;
    }
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        @autoreleasepool {
            [NSThread detachNewThreadWithBlock:^{ @autoreleasepool { tapLoop(); } }];
        }
    });
}

// The receiver uses a private Quartz event source so releasing a network
// session only releases keys/buttons that OmniKVM put down. Neither the tap
// nor the UI thread waits on an AppKit dispatch inside this lock.
static pthread_mutex_t injectLock = PTHREAD_MUTEX_INITIALIZER;
static CGEventSourceRef source;
static bool pressed[128], buttons[32], capsOn;
static CGPoint cursor;
static CFAbsoluteTime clickAt;
static CGPoint clickPoint;
static int clickButton, clickCount;

static CGEventFlags heldFlags(void) {
    CGEventFlags result = capsOn ? kCGEventFlagMaskAlphaShift : 0;
    for (int i = 54; i <= 63; i++) if (i != 57 && pressed[i]) result |= modifierBits(i);
    return result;
}

static void postEvent(CGEventRef e, CGEventFlags flags) {
    if (!e) return;
    CGEventSetFlags(e, flags);
    CGEventSetIntegerValueField(e, kCGEventSourceUserData, kOurMarker);
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}

static void injectKey(int code, bool down, bool repeat) {
    if (code < 0 || code >= 128 || (!down && !pressed[code])) return;
    if (code == 57 && down && !pressed[code]) capsOn = !capsOn;
    pressed[code] = down;
    CGEventRef event = CGEventCreateKeyboardEvent(source, code, down);
    if (!event) return;
    if (modifierBits(code)) CGEventSetType(event, kCGEventFlagsChanged);
    if (repeat) CGEventSetIntegerValueField(event, kCGKeyboardEventAutorepeat, 1);
    CGEventFlags flags = heldFlags();
    if (code >= 123 && code <= 126) flags |= kCGEventFlagMaskNumericPad | kCGEventFlagMaskSecondaryFn;
    postEvent(event, flags);
}

static void injectButton(int code, bool down) {
    if (code < 0 || code >= 32 || buttons[code] == down) return;
    buttons[code] = down;
    CGEventType type = code == 0 ? (down ? kCGEventLeftMouseDown : kCGEventLeftMouseUp)
                     : code == 1 ? (down ? kCGEventRightMouseDown : kCGEventRightMouseUp)
                                 : (down ? kCGEventOtherMouseDown : kCGEventOtherMouseUp);
    CGEventRef event = CGEventCreateMouseEvent(source, type, cursor, code);
    if (!event) return;
    if (down) {
        CFAbsoluteTime now = CFAbsoluteTimeGetCurrent();
        bool nearby = fabs(cursor.x-clickPoint.x) <= 4 && fabs(cursor.y-clickPoint.y) <= 4;
        if (clickButton == code && nearby && now-clickAt <= [NSEvent doubleClickInterval]) clickCount++;
        else clickCount = 1;
        clickAt = now; clickButton = code; clickPoint = cursor;
    }
    CGEventSetIntegerValueField(event, kCGMouseEventClickState, clickCount);
    CGEventSetDoubleValueField(event, kCGMouseEventPressure, down ? 1 : 0);
    postEvent(event, heldFlags());
}

static void injectMove(CGPoint point) {
    CGEventType type = kCGEventMouseMoved;
    int code = 0;
    for (int i=0; i<32; i++) {
        if (buttons[i]) {
            type = i == 0 ? kCGEventLeftMouseDragged :
                   i == 1 ? kCGEventRightMouseDragged : kCGEventOtherMouseDragged;
            code = i;
            break;
        }
    }
    CGEventRef event = CGEventCreateMouseEvent(source, type, point, code);
    if (event) {
        CGEventSetIntegerValueField(event, kCGMouseEventDeltaX, point.x - cursor.x);
        CGEventSetIntegerValueField(event, kCGMouseEventDeltaY, point.y - cursor.y);
        if (type != kCGEventMouseMoved) {
            CGEventSetIntegerValueField(event, kCGMouseEventClickState, clickCount);
            CGEventSetDoubleValueField(event, kCGMouseEventPressure, 1);
        }
        cursor = point;
        postEvent(event, heldFlags());
    }
}

void omniInject(int kind, int x, int y, int dx, int dy, int code, bool down, bool repeat) {
    @autoreleasepool {
        pthread_mutex_lock(&injectLock);
        if (kind == OmniRelease) {
            if (source) {
                for (int i = 0; i < 32; i++) if (buttons[i]) injectButton(i, false);
                for (int i = 0; i < 128; i++) if (pressed[i] && !modifierBits(i)) injectKey(i, false, false);
                for (int i = 54; i <= 63; i++) if (pressed[i]) injectKey(i, false, false);
                CFRelease(source);
                source = NULL;
                clickAt = 0;
            }
        } else if (!omniSuspended()) {
            if (!source) {
                source = CGEventSourceCreate(kCGEventSourceStatePrivate);
                if (source) {
                    CGEventSourceSetLocalEventsSuppressionInterval(source, 0);
                    CGEventSourceSetUserData(source, kOurMarker);
                    cursor = CGPointMake(x, y);
                    capsOn = (CGEventSourceFlagsState(kCGEventSourceStateCombinedSessionState) &
                              kCGEventFlagMaskAlphaShift) != 0;
                }
            }
            if (source) {
                switch (kind) {
                    case OmniMove: injectMove(CGPointMake(x, y)); break;
                    case OmniButton:
                        cursor = CGPointMake(x, y);
                        injectButton(code, down);
                        break;
                    case OmniKey: injectKey(code, down, repeat); break;
                    case OmniWheel: {
                        CGEventRef wheel = CGEventCreateScrollWheelEvent2(source, kCGScrollEventUnitPixel, 2, dy, dx, 0);
                        if (wheel) CGEventSetLocation(wheel, cursor);
                        postEvent(wheel, heldFlags());
                        break;
                    }
                }
            }
        }
        pthread_mutex_unlock(&injectLock);
    }
}
