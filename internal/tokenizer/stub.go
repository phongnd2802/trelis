//go:build !hftokenizers || !cgo

package tokenizer

import (
	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
)

// Load returns the estimate tokenizer: this build has no cgo tokenizer, so
// Chunk sizes are estimated from each text's script mix. The pin in cfg is
// not consulted, so a missing file does not stop a lite build.
func Load(config.Tokenizer) (chunker.Tokenizer, types.TokenizerInfo, error) {
	return chunker.EstimateTokenizer{}, types.TokenizerInfo{Name: EstimateName}, nil
}
