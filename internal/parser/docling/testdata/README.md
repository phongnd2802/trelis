# Fixtures

`scanned.pdf` is the one-page scan the Docling client and layout tests run
against. It was made by rendering `SCANNED INVOICE` and `TOTAL 42` at 64pt in
Noto Sans onto a 1400×500 white image and importing the PNG as a page image
with pdfcpu's `api.ImportImagesFile`. It has one page, is about 22 KB, and has
no text layer (`pdftotext` prints only a newline), so OCR is the only way to
read it.