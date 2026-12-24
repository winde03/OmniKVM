#ifndef OMNI_NATIVE_DARWIN_H
#define OMNI_NATIVE_DARWIN_H

#include <stdbool.h>
#include <stdlib.h>

enum { OmniMove, OmniButton, OmniKey, OmniWheel, OmniRelease, OmniEmergency };

typedef struct {
    char id[64];
    int x, y, w, h, rotation, builtIn;
} OmniDisplay;

// Exported by cgo. No pointer to Go memory is retained by the native backend.
extern int omniCaptured(int kind, int x, int y, int dx, int dy, int code, int down, int repeat);
extern void omniStarted(void);
extern void omniQuit(void);

int omniDisplays(OmniDisplay *out, int cap);
bool omniControlAllowed(void);
bool omniCaptureFailed(void);
void omniRequestAccess(bool reveal);
void omniEnable(bool on);
void omniMonitorSecureInput(void);
void omniRemote(bool on, int x, int y);
void omniIdleCursor(bool idle);
void omniInject(int kind, int x, int y, int dx, int dy, int code, bool down, bool repeat);
void omniSuspend(unsigned int reason, bool on);
bool omniSuspended(void);
bool omniModifierDown(int code, unsigned long long flags);
bool omniUnlocked(void);
bool omniSecondInstance(void);
void omniQuitForUpdate(void);
void omniShowError(const char *message);
void omniRun(const char *url);
unsigned long long omniClipboardVersion(void);
char *omniReadText(void);
bool omniWriteText(const char *text);
bool omniOpenDir(const char *path);

#endif
