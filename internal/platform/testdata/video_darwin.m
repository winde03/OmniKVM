// Exercise the real packet parser and CoreMedia's format reader even on
// machines without video hardware. No window or renderer is instantiated.
#include "../video_darwin.m"
#include <assert.h>

void omniFloatDrawn(unsigned long long t) {}
void omniFloatShowVideo(unsigned long long t, unsigned long long r, NSSize size,
                        Class surfaceClass, void *sample, NSString *hint) { assert(false); }

int main(int argc, char **argv) {
    @autoreleasepool {
        assert(argc==4);
        bool hevc=!strcmp(argv[1],"hevc");
        NSData *key=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
        NSData *next=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[3]]];
        assert(key.length>8 && next.length>8);
        VideoHeaders first={0}, second={0};
        NSMutableData *payload=[NSMutableData data];
        assert(unpackVideo(key.bytes,key.length,hevc,true,&first,payload));
        assert(payload.length>=6 && first.sizes[hevc?2:1]>0);
        [payload setLength:0];
        assert(unpackVideo(next.bytes,next.length,hevc,false,&second,payload));
        assert(payload.length>=6 && second.sizes[0]==0);
        assert(!unpackVideo(next.bytes,next.length,hevc,true,&second,payload));

        OmniDecoder *decoder=omniDecoderCreate();
        assert(decoder);
        assert(!configureVideo(decoder,&first,hevc,640,362));
        assert(!decoder->format);
        bool ready=configureVideo(decoder,&first,hevc,640,360);
        // Format and geometry are validated before creating a hardware session.
        assert(decoder->format && decoder->width==640 && decoder->height==360);
        if (!ready) {
            // Only skip on platforms where even a minimal hardware session
            // is unavailable, independently of our pixel buffer configuration.
            NSDictionary *spec=@{(id)kVTVideoDecoderSpecification_RequireHardwareAcceleratedVideoDecoder:@YES};
            VTDecompressionSessionRef control=NULL;
            OSStatus status=VTDecompressionSessionCreate(NULL,decoder->format,(CFDictionaryRef)spec,
                                                          NULL,NULL,&control);
            fprintf(stderr,"VideoToolbox control session status %d\n",status);
            assert(status!=noErr);
            omniDecoderDestroy(decoder);
            return 77;
        }
        for (NSData *unit in @[key,next,key,next]) {
            CMSampleBufferRef sample=omniDecodeFrame(decoder,hevc,unit==key,640,360,unit.bytes,unit.length);
            assert(sample);
            CVPixelBufferRef pixel=CMSampleBufferGetImageBuffer(sample);
            assert(pixel && CVPixelBufferGetIOSurface(pixel));
            assert(!CVPixelBufferLockBaseAddress(pixel,kCVPixelBufferLock_ReadOnly));
            const uint8_t *y=CVPixelBufferGetBaseAddressOfPlane(pixel,0);
            assert(y && *y>=78 && *y<=115);
            CVPixelBufferUnlockBaseAddress(pixel,kCVPixelBufferLock_ReadOnly);
            omniReleaseSample(sample);
        }
        omniDecoderDestroy(decoder);
        return 0;
    }
}
