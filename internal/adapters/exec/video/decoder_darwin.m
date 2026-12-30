//go:build darwin && cgo

#import <AVFoundation/AVFoundation.h>
#import <mach/mach.h>

// These synchronous Objective-C APIs run only in the disposable worker.
#pragma clang diagnostic ignored "-Wdeprecated-declarations"

int video_over_limit(void) {
    task_vm_info_data_t vm;
    mach_msg_type_number_t count = TASK_VM_INFO_COUNT;
    return task_info(mach_task_self(), TASK_VM_INFO, (task_info_t)&vm, &count) == KERN_SUCCESS
        && vm.phys_footprint > 512ULL * 1024 * 1024;
}

void *video_open(const char *path, int edge, double limit, double *duration) {
    @autoreleasepool {
        NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
        AVURLAsset *asset = [AVURLAsset URLAssetWithURL:url options:@{
            AVURLAssetReferenceRestrictionsKey: @(AVAssetReferenceRestrictionForbidAll),
            AVURLAssetShouldSupportAliasDataReferencesKey: @NO,
            AVURLAssetPreferPreciseDurationAndTimingKey: @YES
        }];
        NSArray *tracks = [asset tracksWithMediaType:AVMediaTypeVideo];
        if (tracks.count != 1 || asset.hasProtectedContent) return NULL;
        AVAssetTrack *track = tracks.firstObject;
        for (id desc in track.formatDescriptions) {
            CMVideoDimensions size = CMVideoFormatDescriptionGetDimensions((CMVideoFormatDescriptionRef)desc);
            if (size.width < 1 || size.height < 1 || size.width > 8192 || size.height > 8192 ||
                (int64_t)size.width * size.height > 16000000) return NULL;
        }
        double total = CMTimeGetSeconds(asset.duration);
        double end = CMTimeGetSeconds(CMTimeRangeGetEnd(track.timeRange));
        if (total > limit || end > limit) return NULL;
        if (!isfinite(total) || total <= 0) total = end;
        *duration = isfinite(total) && total > 0 ? total : 0;
        AVAssetImageGenerator *gen = [[AVAssetImageGenerator alloc] initWithAsset:asset];
        gen.appliesPreferredTrackTransform = YES;
        gen.maximumSize = CGSizeMake(edge, edge);
        gen.requestedTimeToleranceBefore = kCMTimeZero;
        gen.requestedTimeToleranceAfter = kCMTimeZero;
        return gen;
    }
}

void video_close(void *generator) {
    @autoreleasepool { [(AVAssetImageGenerator *)generator release]; }
}

int video_frame(void *generator, double at, double duration, unsigned char *pixels, int edge, int *width, int *height) {
    @autoreleasepool {
        if (!isfinite(at) || at < 0 || at > duration) return 0;
        // A movie's end is exclusive. The public API accepts its endpoint.
        if (duration > 0 && at == duration) at = fmax(0, duration - 0.000001);
        CMTime t = CMTimeMakeWithSeconds(at, 1000000);
        CGImageRef image = [(AVAssetImageGenerator *)generator copyCGImageAtTime:t actualTime:NULL error:NULL];
        if (!image) return 0;
        size_t w = CGImageGetWidth(image), h = CGImageGetHeight(image);
        if (!w || !h || w > edge || h > edge) { CGImageRelease(image); return 0; }
        CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
        CGContextRef ctx = CGBitmapContextCreate(pixels, w, h, 8, w * 4, space,
                                                kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
        CGColorSpaceRelease(space);
        if (!ctx) { CGImageRelease(image); return 0; }
        CGContextSetBlendMode(ctx, kCGBlendModeCopy);
        CGContextDrawImage(ctx, CGRectMake(0, 0, w, h), image);
        CGContextRelease(ctx);
        CGImageRelease(image);
        *width = (int)w;
        *height = (int)h;
        return 1;
    }
}
