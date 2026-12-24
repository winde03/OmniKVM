// Only local synthetic events. No NSApplication, screen, input tap or OS injection.
#include "../window_darwin.m"
#include <assert.h>
static int kinds[64], codes[64], count;
int omniFloatInput(unsigned long long token, unsigned long long rev, int kind, int x, int y,
                   int code, int mods, int dx, int dy, char *text) {
    assert(token==42 && rev==3 && count<64);
    kinds[count]=kind; codes[count++]=code;
    return 1;
}
void omniFloatKey(unsigned long long token,int active) {}
void omniFloatDrawn(unsigned long long token) {}
int omniCaptured(int kind,int x,int y,int dx,int dy,int code,int down,int repeat) { assert(false); return 0; }

@interface TestView : OmniFloatView
- (void)arm;
@end
@implementation TestView
- (BOOL)ready {return YES;}
- (NSWindow *)window {return _armed ? (NSWindow *)self : nil;}
- (BOOL)makeFirstResponder:(NSResponder *)responder {return responder==self;}
- (NSPoint)convertPoint:(NSPoint)p fromView:(NSView *)view {return p;}
- (NSResponder *)firstResponder {return self;}
- (void)arm {_gameKeys=YES; _armed=YES; _pressed=-1; _pixels=NSMakeSize(640,360); _token=42; _revision=3;}
- (void)refreshLabels {}
@end
static NSEvent *evt(NSEventType type,unsigned short code,NSEventModifierFlags flags,BOOL repeat) {
    return [NSEvent keyEventWithType:type location:NSZeroPoint modifierFlags:flags timestamp:1
                        windowNumber:0 context:nil characters:@"" charactersIgnoringModifiers:@""
                        isARepeat:repeat keyCode:code];
}
int main(void) {
    @autoreleasepool {
        TestView *v=[[[TestView alloc] initWithFrame:NSMakeRect(0,0,320,180)] autorelease];
        [v arm];
        for(int code=123; code<=126; ++code) {
            assert([v handleGameEvent:evt(NSEventTypeKeyDown,code,NSEventModifierFlagNumericPad,NO)]);
            assert([v handleGameEvent:evt(NSEventTypeKeyDown,code,NSEventModifierFlagNumericPad,YES)]);
            assert([v handleGameEvent:evt(NSEventTypeKeyUp,code,0,NO)]);
        }
        assert(count==8);
        for(int i=0;i<8;i++) assert(kinds[i]==(i%2 ? FloatGameKeyUp : FloatGameKeyDown) && codes[i]==123+i/2);
        [v handleGameEvent:evt(NSEventTypeFlagsChanged,56,NSEventModifierFlagShift,NO)];
        [v handleGameEvent:evt(NSEventTypeKeyDown,13,NSEventModifierFlagShift,NO)];
        [v handleGameEvent:evt(NSEventTypeKeyDown,49,NSEventModifierFlagShift,NO)];
        [v handleGameEvent:evt(NSEventTypeKeyUp,49,NSEventModifierFlagShift,NO)];
        [v handleGameEvent:evt(NSEventTypeKeyUp,13,NSEventModifierFlagShift,NO)];
        [v handleGameEvent:evt(NSEventTypeFlagsChanged,56,0,NO)];
        int want[]={56,13,49,49,13,56};
        assert(count==14);
        for(int i=0;i<6;i++) assert(kinds[i+8]==(i<3 ? FloatGameKeyDown : FloatGameKeyUp) && codes[i+8]==want[i]);
        [v insertText:@"W" replacementRange:NSMakeRange(0,0)];
        assert(count==14);
        [v handleGameEvent:evt(NSEventTypeKeyDown,0,0,NO)];
        for (int right=0;right<=1;right++) {
            NSEvent *mouse=[NSEvent mouseEventWithType:NSEventTypeLeftMouseDown location:NSMakePoint(152,70)
                        modifierFlags:0 timestamp:3 windowNumber:0 context:nil eventNumber:1 clickCount:1 pressure:1];
            [v pointer:mouse kind:FloatDown code:right];
            [v pointer:mouse kind:FloatUp code:right];
        }
        assert(count==19 && kinds[15]==FloatGameMouseDown && kinds[16]==FloatUp && kinds[17]==FloatGameMouseDown && kinds[18]==FloatUp);
        assert(![v handleGameEvent:evt(NSEventTypeFlagsChanged,55,NSEventModifierFlagCommand,NO)]);
        assert(count==20 && kinds[19]==FloatRelease);
        assert(![v handleGameEvent:evt(NSEventTypeKeyDown,13,0,NO)]);
        [v arm];
        [v setGameKeys:NO];
        assert(count==21 && kinds[20]==FloatRelease);
        assert(![v handleGameEvent:evt(NSEventTypeKeyDown,13,0,NO)]);
    }
    return 0;
}
