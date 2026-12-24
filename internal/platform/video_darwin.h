#ifndef OMNI_VIDEO_DARWIN_H
#define OMNI_VIDEO_DARWIN_H
#include <stdlib.h>
#include <stdbool.h>

typedef struct OmniDecoder OmniDecoder;
OmniDecoder *omniDecoderCreate(void);
void omniDecoderDestroy(OmniDecoder *decoder);
// Returns one retained, already decoded image sample or NULL on failure.
void *omniDecodeFrame(OmniDecoder *decoder, bool hevc, bool keyframe, int width, int height,
                      const void *encoded, size_t length);
void omniReleaseSample(void *sample);
// Consumes the sample regardless of whether its UI target still exists.
void omniPresentSample(unsigned long long token, unsigned long long revision, int width, int height,
                       void *sample, const char *hint);

#ifdef __OBJC__
@protocol OmniVideoSurface
- (void)submitSample:(void *)sample;
@end
void omniFloatShowVideo(unsigned long long token, unsigned long long revision, NSSize size,
                        Class surfaceClass, void *sample, NSString *hint);
#endif
#endif
