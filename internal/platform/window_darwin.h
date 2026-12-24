#ifndef OMNI_WINDOW_DARWIN_H
#define OMNI_WINDOW_DARWIN_H
#include <stdlib.h>
#include <stdbool.h>

enum {
    FloatDown, FloatDrag, FloatUp, FloatHover, FloatWheel, FloatText,
    FloatKey, FloatRelease, FloatClose, FloatGameMouseDown, FloatGameKeyDown, FloatGameKeyUp
};
extern int omniFloatInput(unsigned long long token, unsigned long long revision, int kind,
                          int x, int y, int code, int mods, int dx, int dy, char *text);
extern void omniFloatKey(unsigned long long token, int active);
extern void omniFloatDrawn(unsigned long long token);

void omniFloatOpen(unsigned long long token, const char *title, int x, int y);
void omniFloatPresent(unsigned long long token, unsigned long long revision,
                      int w, int h, const void *encoded, size_t length, const char *status);
void omniFloatGameKeys(unsigned long long token, bool on);
void omniFloatRaise(unsigned long long token);
void omniFloatClose(unsigned long long token);
bool omniFloatVisible(void);
#endif
