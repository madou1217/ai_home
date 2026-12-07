// One JXA process owns the AppKit connection for the capture session. A one-byte
// request reads the next revision; EOF also stops us if the server disappears.
ObjC.import('AppKit');
ObjC.bindFunction('getchar', ['int', []]);
ObjC.bindFunction('puts', ['int', ['char *']]);
ObjC.bindFunction('fflush', ['int', ['void *']]);
function run(argv) {
  const maxText = Number(argv[0]);
  const maxImage = Number(argv[1]);
  const maxPixels = Number(argv[2]);
  const board = $.NSPasteboard.generalPasteboard;
  const fileOptions = $.NSDictionary.dictionaryWithObjectForKey(
    $.NSNumber.numberWithBool(true), $.NSPasteboardURLReadingFileURLsOnlyKey);
  const urlClasses = $.NSArray.arrayWithObject($.NSURL);
  let previous = null;

  function snapshot() {
    const urls = board.readObjectsForClassesOptions(urlClasses, fileOptions);
    if (urls && urls.count > 0) {
      const files = [];
      let bytes = 0;
      for (let i = 0; i < urls.count; i++) {
        const path = urls.objectAtIndex(i).path;
        bytes += path.lengthOfBytesUsingEncoding($.NSUTF8StringEncoding) + 1;
        if (bytes > maxText) return {};
        files.push(ObjC.unwrap(path));
      }
      return {kind: 'file', files: files};
    }

    const png = board.dataForType($.NSPasteboardTypePNG);
    if (png && png.length > 0) {
      if (png.length > maxImage) return {};
      return {kind: 'image', mime: 'image/png', data: ObjC.unwrap(png.base64EncodedStringWithOptions(0))};
    }
    // Finder and image editors can publish only a TIFF representation.
    const imageType = board.availableTypeFromArray($.NSBitmapImageRep.imageTypes);
    if (ObjC.unwrap(imageType)) {
      const data = board.dataForType(imageType);
      const rep = data.length > 0 ? $.NSBitmapImageRep.imageRepWithData(data) : null;
      if (rep && rep.pixelsWide > 0 && rep.pixelsHigh > 0 &&
          rep.pixelsWide * rep.pixelsHigh <= maxPixels) {
        const encoded = rep.representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $.NSDictionary.dictionary);
        if (encoded && encoded.length > 0 && encoded.length <= maxImage) {
          return {kind: 'image', mime: 'image/png', data: ObjC.unwrap(encoded.base64EncodedStringWithOptions(0))};
        }
      }
      return {};
    }

    let text = board.stringForType($.NSPasteboardTypeString);
    if (!text.length) {
      const rtf = board.dataForType($.NSPasteboardTypeRTF);
      if (rtf.length > 0 && rtf.length <= maxText) {
        text = $.NSAttributedString.alloc.initWithRTFDocumentAttributes(rtf, null).string;
      }
    }
    if (text && text.length > 0 && text.lengthOfBytesUsingEncoding($.NSUTF8StringEncoding) <= maxText) {
      return {kind: 'text', text: ObjC.unwrap(text)};
    }
    return {};
  }

  while ($.getchar() !== -1) {
    const revision = board.changeCount;
    let reply = {};
    if (revision !== previous) {
      reply = snapshot();
      if (reply.kind) {
        const app = $.NSWorkspace.sharedWorkspace.frontmostApplication;
        reply.source = {};
        if (ObjC.unwrap(app)) {
          reply.source = {name: ObjC.unwrap(app.localizedName), bundleID: ObjC.unwrap(app.bundleIdentifier)};
        }
      }
      // If another copy raced the read, discard the mixed result and retry.
      if (board.changeCount === revision) {
        previous = revision;
        reply.changed = true;
      } else {
        reply = {};
      }
    }
    $.puts(JSON.stringify(reply));
    $.fflush(null);
  }
}
