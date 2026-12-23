// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package ollama

import (
	"context"
	"fmt"

	ollamaapi "github.com/ollama/ollama/api"
)

// ListedModel holds Ollama model metadata returned by ListModels.
type ListedModel struct {
	Name          string
	Model         string
	Digest        string
	ParameterSize string
	Quantization  string
}

// ListModels queries the local Ollama server version and lists available models.
func ListModels(ctx context.Context) (version string, models []ListedModel, err error) {
	api, err := ollamaapi.ClientFromEnvironment()
	if err != nil {
		return "", nil, fmt.Errorf("create ollama api client: %w", err)
	}
	ver, err := api.Version(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("query ollama version: %w", err)
	}
	listed, err := api.List(ctx)
	if err != nil {
		return ver, nil, fmt.Errorf("list ollama models: %w", err)
	}
	out := make([]ListedModel, 0, len(listed.Models))
	for _, m := range listed.Models {
		out = append(out, ListedModel{
			Name:          m.Name,
			Model:         m.Model,
			Digest:        m.Digest,
			ParameterSize: m.Details.ParameterSize,
			Quantization:  m.Details.QuantizationLevel,
		})
	}
	return ver, out, nil
}

// UnloadModel asks Ollama to release a model's memory so the next model has
// the full GPU. It is best effort and ignores errors.
func UnloadModel(ctx context.Context, model string) {
	api, err := ollamaapi.ClientFromEnvironment()
	if err != nil {
		return
	}
	_ = api.Generate(ctx, &ollamaapi.GenerateRequest{
		Model:     model,
		KeepAlive: &ollamaapi.Duration{Duration: 0},
	}, func(ollamaapi.GenerateResponse) error { return nil })
}
