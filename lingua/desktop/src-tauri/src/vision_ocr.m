#import <Foundation/Foundation.h>
#import <Vision/Vision.h>
#import <CoreML/CoreML.h>
#include <stdlib.h>
#include <string.h>

char *lingua_vision_ocr(const unsigned char *bytes, size_t length, const char *language, char **error_out) {
    @autoreleasepool {
        @try {
            NSData *data = [NSData dataWithBytes:bytes length:length];
            VNRecognizeTextRequest *request = [[VNRecognizeTextRequest alloc] init];
            request.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
            request.usesLanguageCorrection = YES;
            // Avoid an unbounded first-run ANE model compile in remote/headless sessions.
            if (@available(macOS 14.0, *)) {
                NSDictionary *stages = [request supportedComputeStageDevicesAndReturnError:NULL];
                for (VNComputeStage stage in stages) {
                    for (id device in stages[stage]) {
                        if ([device isKindOfClass:MLCPUComputeDevice.class]) {
                            [request setComputeDevice:device forComputeStage:stage];
                            break;
                        }
                    }
                }
            } else {
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
                request.usesCPUOnly = YES;
#pragma clang diagnostic pop
            }
            NSString *lang = [NSString stringWithUTF8String:language];
            NSDictionary *codes = @{@"简体中文":@"zh-Hans", @"English":@"en-US", @"日本語":@"ja-JP", @"한국어":@"ko-KR"};
            NSString *code = codes[lang];
            if (code) request.recognitionLanguages = @[code];
            else if (@available(macOS 13.0, *)) request.automaticallyDetectsLanguage = YES;
            else request.recognitionLanguages = @[@"en-US", @"zh-Hans"];
            VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithData:data options:@{}];
            NSError *error = nil;
            if (![handler performRequests:@[request] error:&error]) {
                *error_out = strdup((error.localizedDescription ?: @"Vision OCR failed").UTF8String);
                return NULL;
            }
            NSMutableArray<NSString *> *lines = [NSMutableArray array];
            for (VNRecognizedTextObservation *observation in request.results) {
                VNRecognizedText *candidate = [[observation topCandidates:1] firstObject];
                if (candidate.string.length) [lines addObject:candidate.string];
            }
            return strdup([[lines componentsJoinedByString:@"\n"] UTF8String]);
        } @catch (NSException *exception) {
            *error_out = strdup((exception.reason ?: @"Vision OCR failed").UTF8String);
            return NULL;
        }
    }
}
void lingua_vision_free(char *value) { free(value); }
