#import <AppKit/AppKit.h>
#import <AVFoundation/AVFoundation.h>
#import <VideoToolbox/VideoToolbox.h>
#include "video_darwin.h"
#include "window_darwin.h"

// Each window has a separate decoder. The Go side serializes access but
// never holds AppKit's rendering queue lock while waiting for VideoToolbox.
struct OmniDecoder {
    CMVideoFormatDescriptionRef format;
    VTDecompressionSessionRef session;
    int width, height;
    bool hevc;
    int64_t sequence;
};

OmniDecoder *omniDecoderCreate(void) {
    return calloc(1, sizeof(OmniDecoder));
}

static void resetDecoder(OmniDecoder *d) {
    if (d->session) {
        VTDecompressionSessionInvalidate(d->session);
        CFRelease(d->session);
    }
    if (d->format) CFRelease(d->format);
    *d=(OmniDecoder){0};
}

void omniDecoderDestroy(OmniDecoder *d) {
    if (!d) return;
    @autoreleasepool {
        resetDecoder(d);
        free(d);
    }
}

// Accept both three- and four-byte Annex B start codes. Parameter sets
// belong in CMVideoFormatDescription, not in CoreMedia's length-prefixed
// slice buffer. Never read, retain or mutate caller storage after return.
typedef struct {
    const uint8_t *sets[3];
    size_t sizes[3];
    bool picture;
} VideoHeaders;

static size_t startCode(const uint8_t *bytes, size_t length, size_t offset) {
    for (size_t i=offset; i+2<length; ++i) {
        if (bytes[i]==0 && bytes[i+1]==0 && bytes[i+2]==1) return i;
    }
    return length;
}

static bool unpackVideo(const uint8_t *bytes, size_t length, bool hevc, bool key,
                        VideoHeaders *headers, NSMutableData *out) {
    size_t pos=startCode(bytes,length,0);
    if (pos>1 || (pos==1 && bytes[0]!=0)) return false;
    unsigned units=0;
    while (pos<length) {
        size_t begin=pos+3;
        pos=startCode(bytes,length,begin);
        size_t end=pos;
        while (end>begin && !bytes[end-1]) --end;
        if (++units>2048 || end-begin<(hevc ? 3u : 2u)) return false;
        const uint8_t *nal=bytes+begin;
        if (nal[0]&0x80 || (hevc && !(nal[1]&7))) return false;
        int type=hevc ? (nal[0]>>1)&63 : nal[0]&31;
        int index=hevc ? type-32 : type-7;
        size_t n=end-begin;
        if (index>=0 && index<(hevc ? 3 : 2)) {
            if (!key || n>65535) return false;
            if (headers->sizes[index] &&
                (headers->sizes[index]!=n || memcmp(headers->sets[index],nal,n))) return false;
            headers->sets[index]=nal;
            headers->sizes[index]=n;
        } else if (hevc ? type<32 : type==1 || type==5) {
            bool idr=hevc ? type>=16 && type<=21 : type==5;
            if (idr!=key) return false;
            headers->picture=true;
            uint32_t count=CFSwapInt32HostToBig((uint32_t)n);
            [out appendBytes:&count length:4];
            [out appendBytes:nal length:n];
        }
        // Ignore AUD, filler and supplemental information units.
    }
    return headers->picture && (!key || (headers->sizes[0] && headers->sizes[1] &&
                                         (!hevc || headers->sizes[2])));
}

static void decodedVideo(void *ref, void *output, OSStatus status, VTDecodeInfoFlags info,
                         CVImageBufferRef image, CMTime pts, CMTime duration) {
    CVPixelBufferRef *result=output;
    if (status==noErr && image && !(info&kVTDecodeInfo_FrameDropped) && !*result)
        *result=CVPixelBufferRetain(image);
}

static bool configureVideo(OmniDecoder *d, VideoHeaders *headers, bool hevc, int w, int h) {
    CMVideoFormatDescriptionRef format=NULL;
    OSStatus status=hevc ?
        CMVideoFormatDescriptionCreateFromHEVCParameterSets(NULL,3,headers->sets,headers->sizes,4,NULL,&format) :
        CMVideoFormatDescriptionCreateFromH264ParameterSets(NULL,2,headers->sets,headers->sizes,4,&format);
    if (status || !format) return false;
    CMVideoDimensions dims=CMVideoFormatDescriptionGetDimensions(format);
    CGSize visible=CMVideoFormatDescriptionGetPresentationDimensions(format,false,true);
    // SPS dimensions can include macroblock padding, e.g. 1088 for 1080p.
    if (dims.width<w || dims.width>w+63 || dims.height<h || dims.height>h+63 ||
        visible.width!=w || visible.height!=h) {
        CFRelease(format);
        return false;
    }
    if (d->session && CMFormatDescriptionEqual(format,d->format)) {
        CFRelease(format);
        return true;
    }
    resetDecoder(d);
    d->format=format;
    d->width=w;
    d->height=h;
    d->hevc=hevc;
    NSDictionary *spec=@{(id)kVTVideoDecoderSpecification_RequireHardwareAcceleratedVideoDecoder:@YES};
    NSDictionary *attributes=@{
        (id)kCVPixelBufferPixelFormatTypeKey:@(kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange),
        (id)kCVPixelBufferIOSurfacePropertiesKey:@{},
        (id)kCVPixelBufferMetalCompatibilityKey:@YES
    };
    VTDecompressionOutputCallbackRecord cb={decodedVideo,NULL};
    status=VTDecompressionSessionCreate(NULL,format,(CFDictionaryRef)spec,
                                        (CFDictionaryRef)attributes,&cb,&d->session);
    if (status || !d->session) return false;
    VTSessionSetProperty(d->session,kVTDecompressionPropertyKey_RealTime,kCFBooleanTrue);
    CFTypeRef hardware=NULL;
    status=VTSessionCopyProperty(d->session,kVTDecompressionPropertyKey_UsingHardwareAcceleratedVideoDecoder,
                                 NULL,&hardware);
    bool ok=!status && hardware && CFEqual(hardware,kCFBooleanTrue);
    if (hardware) CFRelease(hardware);
    return ok;
}

static void releaseSlices(void *context, void *memory, size_t n) {
    [(NSData *)context release];
}

// For a low-delay access unit there are no reordered B frames. Passing 0
// decode flags guarantees the output callback has run on return. Retain
// the IOSurface-backed image, never lock or copy decoded pixels on the CPU.
static CMSampleBufferRef decodeVideo(OmniDecoder *d, bool hevc, bool key, int w, int h,
                                      const uint8_t *bytes, size_t length) {
    if (!bytes || !length || length>6*1024*1024 || w<2 || w>4096 || h<2 || h>4096 ||
        (w&1) || (h&1) || w*h>4096*2160) return NULL;
    NSMutableData *avcc=[NSMutableData dataWithCapacity:length];
    VideoHeaders headers={0};
    if (!unpackVideo(bytes,length,hevc,key,&headers,avcc)) return NULL;
    if (key && !configureVideo(d,&headers,hevc,w,h)) return NULL;
    if (!d->session || d->hevc!=hevc || d->width!=w || d->height!=h) return NULL;

    CMBlockBufferRef buffer=NULL;
    size_t size=avcc.length;
    // The framework may keep compressed data past the decode callback.
    CMBlockBufferCustomBlockSource owner={
        kCMBlockBufferCustomBlockSourceVersion,NULL,releaseSlices,[avcc retain]
    };
    OSStatus status=CMBlockBufferCreateWithMemoryBlock(NULL,avcc.mutableBytes,size,NULL,
                                                        &owner,0,size,0,&buffer);
    if (status || !buffer) {
        [avcc release];
        return NULL;
    }
    CMSampleTimingInfo timing={kCMTimeInvalid,CMTimeMake(++d->sequence,120),kCMTimeInvalid};
    CMSampleBufferRef input=NULL;
    status=CMSampleBufferCreateReady(NULL,buffer,d->format,1,1,&timing,1,&size,&input);
    CFRelease(buffer);
    if (status || !input) return NULL;
    CVPixelBufferRef image=NULL;
    status=VTDecompressionSessionDecodeFrame(d->session,input,0,&image,NULL);
    CFRelease(input);
    if (!image) return NULL;
    CMVideoFormatDescriptionRef display=NULL;
    if (status || !CVPixelBufferGetIOSurface(image) ||
        CVPixelBufferGetWidth(image)<w || CVPixelBufferGetWidth(image)>w+63 ||
        CVPixelBufferGetHeight(image)<h || CVPixelBufferGetHeight(image)>h+63 ||
        CMVideoFormatDescriptionCreateForImageBuffer(NULL,image,&display)!=noErr || !display) {
        CVPixelBufferRelease(image);
        return NULL;
    }
    CMSampleBufferRef sample=NULL;
    status=CMSampleBufferCreateReadyWithImageBuffer(NULL,image,display,&timing,&sample);
    CFRelease(display);
    CVPixelBufferRelease(image);
    if (status || !sample) return NULL;
    CFArrayRef attachments=CMSampleBufferGetSampleAttachmentsArray(sample,true);
    if (!attachments || !CFArrayGetCount(attachments)) {
        CFRelease(sample);
        return NULL;
    }
    CFDictionarySetValue((CFMutableDictionaryRef)CFArrayGetValueAtIndex(attachments,0),
                         kCMSampleAttachmentKey_DisplayImmediately,kCFBooleanTrue);
    return sample;
}

void *omniDecodeFrame(OmniDecoder *d, bool hevc, bool key, int width, int height,
                      const void *encoded, size_t length) {
    @autoreleasepool {
        if (!d) return NULL;
        CMSampleBufferRef sample=decodeVideo(d,hevc,key,width,height,encoded,length);
        if (!sample) resetDecoder(d);
        return sample;
    }
}

void omniReleaseSample(void *sample) {
    if (sample) CFRelease(sample);
}

// AVFoundation handles the final YUV conversion and scaling in a hardware
// display layer. This view is entirely passive: its parent retains all mouse,
// keyboard, IME, drag and focus handling, including local title controls.
@interface OmniGameView : NSView <OmniVideoSurface>
@end
@implementation OmniGameView
- (CALayer *)makeBackingLayer {
    AVSampleBufferDisplayLayer *layer=[AVSampleBufferDisplayLayer layer];
    layer.videoGravity=AVLayerVideoGravityResize;
    return layer;
}
- (NSView *)hitTest:(NSPoint)point { return nil; }
- (void)submitSample:(void *)sample {
    AVSampleBufferDisplayLayer *layer=(AVSampleBufferDisplayLayer *)self.layer;
    id<AVQueuedSampleBufferRendering> renderer=layer;
    AVQueuedSampleBufferRenderingStatus status=AVQueuedSampleBufferRenderingStatusUnknown;
    if (@available(macOS 14.0,*)) {
        renderer=layer.sampleBufferRenderer;
        status=layer.sampleBufferRenderer.status;
    }
#if __MAC_OS_X_VERSION_MIN_REQUIRED < 140000
    else status=layer.status;
#endif
    // These are already decoded, independent images. Keep queues bounded
    // if the display has paused or the window has been occluded.
    if (status==AVQueuedSampleBufferRenderingStatusFailed || !renderer.readyForMoreMediaData)
        [renderer flush];
    [renderer enqueueSampleBuffer:sample];
}
@end

void omniPresentSample(unsigned long long token, unsigned long long revision, int w, int h,
                       void *sample, const char *hint) {
    @autoreleasepool {
        NSString *message=[NSString stringWithUTF8String:hint];
        dispatch_async(dispatch_get_main_queue(), ^{
            omniFloatShowVideo(token,revision,NSMakeSize(w,h),OmniGameView.class,sample,message);
            omniReleaseSample(sample);
            omniFloatDrawn(token);
        });
    }
}
