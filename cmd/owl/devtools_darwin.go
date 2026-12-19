//go:build darwin && !headless

package main

/*
#cgo CFLAGS: -mmacosx-version-min=11.0 -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework WebKit

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

@interface OwlWKInspector : NSObject
- (void)show;
- (void)showConsole;
@end

@interface WKWebView (OwlWebInspector)
- (OwlWKInspector *)_inspector;
@end

static WKWebView *owlFindWKWebView(NSView *view) {
	if (view == nil) {
		return nil;
	}
	if ([view isKindOfClass:[WKWebView class]]) {
		return (WKWebView *)view;
	}
	for (NSView *sub in [view subviews]) {
		WKWebView *found = owlFindWKWebView(sub);
		if (found != nil) {
			return found;
		}
	}
	return nil;
}

static void owlOpenMacWebInspector(void *windowPtr) {
	if (windowPtr == NULL) {
		return;
	}
	dispatch_async(dispatch_get_main_queue(), ^{
		NSWindow *nsWindow = (NSWindow *)windowPtr;
		if (nsWindow == nil) {
			return;
		}
		WKWebView *webView = owlFindWKWebView([nsWindow contentView]);
		if (webView == nil) {
			return;
		}
		@try {
#if MAC_OS_X_VERSION_MAX_ALLOWED >= 130300
			if (@available(macOS 13.3, *)) {
				if ([webView respondsToSelector:@selector(setInspectable:)]) {
					[webView setInspectable:YES];
				}
			}
#endif
			[webView.configuration.preferences setValue:@YES forKey:@"developerExtrasEnabled"];
			if ([webView respondsToSelector:@selector(_inspector)]) {
				id inspector = [webView _inspector];
				if (inspector != nil && [inspector respondsToSelector:@selector(show)]) {
					[inspector show];
				}
			}
		} @catch (NSException *exception) {
			NSLog(@"[Owl] Failed to open Web Inspector: %@", exception.reason);
		}
	});
}
*/
import "C"

import "github.com/wailsapp/wails/v3/pkg/application"

func openNativeDevTools(win *application.WebviewWindow) {
	if win == nil {
		return
	}
	// Trigger native WKWebView Web Inspector directly so it always appears on macOS 12-15+
	// even when Wails's default public build omits private_mac_apis or skips developerExtrasEnabled.
	if ptr := win.NativeWindow(); ptr != nil {
		C.owlOpenMacWebInspector(ptr)
		return
	}
	win.OpenDevTools()
}
