package docling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/phongnd2802/trelis/internal/types"
)

// Converter adapts a docling-serve Client and the layout map to the
// interfaces.SourceConverter ingest runs. It is the one place that knows a
// rejected conversion means the Source File itself cannot be read.
type Converter struct {
	client *Client
}

// NewConverter returns the converter over client.
func NewConverter(client *Client) *Converter {
	return &Converter{client: client}
}

// Name is the Document's recorded parser name for the conversion.
func (c *Converter) Name() types.DocumentParser { return types.DocumentParserDocling }

// Convert submits the Source File, aligns the DoclingDocument onto the
// returned Markdown and returns both, with the layout as its JSON entries.
// A permanent rejection becomes a *types.UnparseableError with the reason
// ingest stores, so the workflow does not retry it; every other failure is
// returned as it is, which keeps a network error, a 5xx or a timeout
// retryable.
func (c *Converter) Convert(ctx context.Context, req types.ConversionRequest,
	heartbeat func(),
) (*types.ConversionResult, error) {
	result, err := c.client.Convert(ctx, ConvertRequest{
		FileName: req.FileName,
		Content:  req.Content,
		ForceOCR: req.ForceOCR,
	}, heartbeat)
	if err != nil {
		if errors.Is(err, ErrRejected) {
			return nil, types.NewUnparseableError("the Source File could not be parsed", err)
		}
		return nil, err
	}
	entries, err := Align(result.Document, result.Markdown)
	if err != nil {
		return nil, err
	}
	layout, err := json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("docling: encode layout: %w", err)
	}
	return &types.ConversionResult{Markdown: result.Markdown, Layout: layout}, nil
}
