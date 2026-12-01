// Copyright (C) 2026 Tencent. All rights reserved.
// Originally part of WeKnora (https://github.com/Tencent/WeKnora), MIT
// License, by way of Omnisc. Modified for Trelis: the set is the plain-text
// formats plus whatever anydoc converts plus, when OCR is configured, the
// image formats Docling OCRs, instead of Omnisc's fixed list. See NOTICE.

package utils

import (
	"github.com/phongnd2802/trelis/internal/parser"
)

// NormalizeImportExtension lowercases an extension and strips surrounding
// whitespace and one leading dot, so callers can pass "xlsx", ".XLSX" or a
// raw user-supplied file_type.
func NormalizeImportExtension(ext string) string {
	return parser.NormalizeFileType(ext)
}

// IsSupportedImportExtension reports whether a bare extension can be
// uploaded: exactly the types ingest can parse (parser.SupportedFileTypes),
// whether or not the anydoc binding is linked into this build, so the answer
// is the same everywhere. Image types count only when converter is true,
// because they need the Docling Converter.
func IsSupportedImportExtension(ext string, converter bool) bool {
	return parser.SupportsFileType(ext, converter)
}

// IsImageImportExtension reports whether a bare extension names an image that
// only OCR reads, so an upload can say why it is refused without OCR.
func IsImageImportExtension(ext string) bool {
	return parser.IsImageFileType(ext)
}
