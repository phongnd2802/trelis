// Package tokenizer loads the tokenizer Chunk sizes are counted with: the
// embedding model's own tokenizer when the hftokenizers cgo build links it,
// and the estimate tokenizer otherwise.
package tokenizer

// EstimateName is the tokenizer name a build without the real tokenizer
// reports.
const EstimateName = "estimate"
