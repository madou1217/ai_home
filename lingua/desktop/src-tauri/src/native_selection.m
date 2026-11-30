#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>
#include <unistd.h>
#include <string.h>

static id attr(AXUIElementRef node, CFStringRef key) {
    CFTypeRef value = NULL;
    if (AXUIElementCopyAttributeValue(node, key, &value) != kAXErrorSuccess) return nil;
    return CFBridgingRelease(value);
}
static BOOL secure(AXUIElementRef node) {
    return [attr(node, kAXSubroleAttribute) isEqual:@"AXSecureTextField"];
}
int lingua_ax_trusted(void) { return AXIsProcessTrusted(); }
void lingua_ax_request(void) {
    NSDictionary *options = @{(__bridge NSString *)kAXTrustedCheckOptionPrompt:@YES};
    AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options);
}
// Explicit shortcut only. Do not read the full editor value, traverse unrelated
// windows, synthesize copy, or alter another application's accessibility state.
char *lingua_ax_selection(char **error) {
    @autoreleasepool {
        if (!AXIsProcessTrusted()) { *error=strdup("需要在系统设置中允许 Lingua 的辅助功能权限。"); return NULL; }
        AXUIElementRef system=AXUIElementCreateSystemWide();
        AXUIElementSetMessagingTimeout(system, 0.15);
        __attribute__((objc_precise_lifetime)) id focused=attr(system,kAXFocusedUIElementAttribute);
        CFRelease(system);
        if (!focused || CFGetTypeID((__bridge CFTypeRef)focused)!=AXUIElementGetTypeID()) {
            *error=strdup("当前应用没有可访问的选区。"); return NULL;
        }
        AXUIElementRef node=(__bridge AXUIElementRef)focused;
        pid_t pid=0; AXUIElementGetPid(node,&pid);
        if (pid==getpid()) { *error=strdup("请在其他应用选中文字，或使用翻译剪贴板。"); return NULL; }
        // Only the focused element and its bounded ancestor chain.
        for (int i=0;node && i<5;i++) {
            AXUIElementSetMessagingTimeout(node,0.15);
            if (secure(node)) { *error=strdup("安全输入框不允许翻译。"); return NULL; }
            id role=attr(node,kAXRoleAttribute);
            if ([role isEqual:@"AXApplication"] || [role isEqual:@"AXWindow"]) break;
            id value=attr(node,kAXSelectedTextAttribute);
            if (![value isKindOfClass:NSString.class] || ![value length]) {
                id range=attr(node,CFSTR("AXSelectedTextMarkerRange"));
                if(range){
                    CFTypeRef text=NULL;
                    if(AXUIElementCopyParameterizedAttributeValue(node,CFSTR("AXStringForTextMarkerRange"),(__bridge CFTypeRef)range,&text)==kAXErrorSuccess)
                        value=CFBridgingRelease(text);
                }
            }
            if ([value isKindOfClass:NSString.class] && [value length]) {
                if ([value length]>80000) { *error=strdup("选区过长，请缩小选区。"); return NULL; }
                return strdup([value UTF8String]);
            }
            id parent=attr(node,kAXParentAttribute);
            if (!parent || CFGetTypeID((__bridge CFTypeRef)parent)!=AXUIElementGetTypeID()) break;
            focused=parent; node=(__bridge AXUIElementRef)focused;
        }
        *error=strdup("当前应用未提供选中文字；可主动复制后使用剪贴板翻译。");
        return NULL;
    }
}
void lingua_selection_free(char *value){free(value);}
