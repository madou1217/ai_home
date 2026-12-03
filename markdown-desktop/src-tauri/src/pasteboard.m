#import <AppKit/AppKit.h>
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>

char *markdown_read_pasteboard(bool interactive) {
    @autoreleasepool {
        NSPasteboard *board = NSPasteboard.generalPasteboard;
        if (@available(macOS 15.4, *)) {
            if (board.accessBehavior == NSPasteboardAccessBehaviorAlwaysDeny ||
                (!interactive && board.accessBehavior != NSPasteboardAccessBehaviorAlwaysAllow)) return NULL;
        }
        if ([board.types containsObject:NSPasteboardTypeFileURL]) {
            NSArray *files = [board readObjectsForClasses:@[NSURL.class]
                options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
            if (files.count != 1) return NULL;
            NSString *path = ((NSURL *)files.firstObject).path;
            return path.fileSystemRepresentation ? strdup(path.fileSystemRepresentation) : NULL;
        }
        NSString *text = [board stringForType:NSPasteboardTypeString];
        return text.length && text.length <= 32768 && text.UTF8String ? strdup(text.UTF8String) : NULL;
    }
}

void markdown_free_pasteboard(char *text) { free(text); }
