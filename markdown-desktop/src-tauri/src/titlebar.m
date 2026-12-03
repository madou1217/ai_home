#import <AppKit/AppKit.h>

typedef struct { double left, top, right, bottom; } WebRect;

static NSArray<NSValue *> *copyRects(const WebRect *source, size_t count) {
    NSMutableArray *rects = [NSMutableArray arrayWithCapacity:count];
    for (size_t i = 0; i < count; ++i) {
        WebRect r = source[i];
        [rects addObject:[NSValue valueWithRect:NSMakeRect(r.left, r.top, r.right - r.left, r.bottom - r.top)]];
    }
    return rects;
}

static BOOL containsPoint(NSArray<NSValue *> *rects, NSPoint point) {
    for (NSValue *value in rects) {
        if (NSPointInRect(point, value.rectValue)) return YES;
    }
    return NO;
}

static BOOL hitsTrafficLight(NSWindow *window, NSPoint location) {
    NSWindowButton types[] = { NSWindowCloseButton, NSWindowMiniaturizeButton, NSWindowZoomButton };
    for (size_t i = 0; i < sizeof(types) / sizeof(types[0]); ++i) {
        NSButton *button = [window standardWindowButton:types[i]];
        if (button && !button.hiddenOrHasHiddenAncestor &&
            NSPointInRect([button convertPoint:location fromView:nil], button.bounds)) return YES;
    }
    return NO;
}

// A transparent native hit target over the webview. Returning nil leaves editing,
// toolbar controls and the standard titlebar buttons in their normal responder chain.
@interface AIHMarkdownDragView : NSView
@property(nonatomic, copy) NSArray<NSValue *> *regions;
@property(nonatomic, copy) NSArray<NSValue *> *controls;
@property(nonatomic) NSPoint pressLocation;
@property(nonatomic) NSPoint originAtPress;
@end

@implementation AIHMarkdownDragView
- (BOOL)isFlipped { return YES; }
- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }
- (BOOL)mouseDownCanMoveWindow { return NO; }
- (NSView *)hitTest:(NSPoint)point {
    NSWindow *window = self.window;
    if (window.attachedSheet || (window.styleMask & NSWindowStyleMaskFullScreen)) return nil;
    NSPoint p = [self convertPoint:point fromView:self.superview];
    NSRect bounds = self.bounds;
    if (NSIsEmptyRect(bounds) || !NSPointInRect(p, bounds)) return nil;
    NSPoint unit = NSMakePoint((p.x - NSMinX(bounds)) / NSWidth(bounds),
                               (p.y - NSMinY(bounds)) / NSHeight(bounds));
    if (!containsPoint(self.regions, unit) || containsPoint(self.controls, unit) ||
        hitsTrafficLight(window, [self convertPoint:p toView:nil])) return nil;
    return self;
}
- (void)mouseDown:(NSEvent *)event {
    if (event.clickCount == 2) { [self.window performZoom:nil]; return; }
    self.pressLocation = [self.window convertPointToScreen:event.locationInWindow];
    self.originAtPress = self.window.frame.origin;
}
- (void)mouseDragged:(NSEvent *)event {
    if (event.clickCount > 1) return;
    NSWindow *window = self.window;
    NSPoint location = [window convertPointToScreen:event.locationInWindow];
    NSRect frame = window.frame;
    frame.origin = NSMakePoint(self.originAtPress.x + location.x - self.pressLocation.x,
                               self.originAtPress.y + location.y - self.pressLocation.y);
    for (NSScreen *screen in NSScreen.screens) {
        if (NSPointInRect(location, screen.frame)) {
            frame = [window constrainFrameRect:frame toScreen:screen];
            break;
        }
    }
    [window setFrameOrigin:frame.origin];
}
@end

void markdown_set_titlebar_regions(NSWindow *window, const WebRect *regions, size_t count,
                                    const WebRect *controls, size_t controlCount) {
    NSView *content = window.contentView;
    if (!content) return;
    AIHMarkdownDragView *overlay = nil;
    for (NSView *view in content.subviews) {
        if ([view isKindOfClass:AIHMarkdownDragView.class]) { overlay = (AIHMarkdownDragView *)view; break; }
    }
    if (!overlay) {
        overlay = [[AIHMarkdownDragView alloc] initWithFrame:content.bounds];
        overlay.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
        overlay.accessibilityElement = NO;
        [content addSubview:overlay positioned:NSWindowAbove relativeTo:nil];
    }
    overlay.regions = copyRects(regions, count);
    overlay.controls = copyRects(controls, controlCount);
}
