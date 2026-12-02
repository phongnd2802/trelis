// Package buildinfo reports the revision a binary was built from and describes
// the prompts and models it carries, so GET /version can name them.
package buildinfo

import (
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
)

// Revision is the git revision this binary was built from. It is set at link
// time with
//
//	-ldflags "-X github.com/phongnd2802/trelis/internal/buildinfo.Revision=<revision>"
//
// and reports "unknown" when a build does not set it.
var Revision = "unknown"

// Describe returns the version information the service answers GET /version
// with: Revision, the registry's Prompt Versions, one entry per configured
// model role, the tokenizer Chunk sizes are counted with and the effective
// chunking configuration. An unconfigured role is left out, and a role's base
// URL, key and price never appear.
func Describe(models config.Models, registry *prompts.Registry, chunking config.Chunking, tok types.TokenizerInfo) types.VersionInfo {
	names := registry.Names()
	info := types.VersionInfo{
		Revision:  Revision,
		PromptSet: registry.SetVersion(),
		Prompts:   make(map[string]string, len(names)),
		Models:    make(map[string]types.ModelInfo),
		Tokenizer: tok,
		Chunking: types.ChunkingInfo{
			Strategy:        chunking.Strategy,
			ChunkSize:       chunking.ChunkSize,
			ChunkOverlap:    chunking.ChunkOverlap,
			MergePeers:      chunking.MergePeers,
			MinChunkSize:    chunking.MinChunkSize,
			ParentChild:     chunking.ParentChild,
			ParentChunkSize: chunking.ParentChunkSize,
		},
	}
	for _, name := range names {
		info.Prompts[name] = registry.Version(name)
	}
	for role, chat := range map[string]config.ChatRole{
		"chat":       models.Chat,
		"extraction": models.Extraction,
		"judge":      models.Judge,
	} {
		if chat.Configured() {
			info.Models[role] = types.ModelInfo{Model: chat.Model, Protocol: string(chat.Protocol)}
		}
	}
	if models.Embedding.Configured() {
		info.Models["embedding"] = types.ModelInfo{Model: models.Embedding.Model}
	}
	if models.Rerank.Configured() {
		info.Models["rerank"] = types.ModelInfo{Model: models.Rerank.Model}
	}
	return info
}
