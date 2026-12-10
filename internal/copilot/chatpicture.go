package copilot

import (
	"bytes"
	"context"
	"strings"
	"unicode/utf8"

	"hearth/internal/fault"
	"hearth/internal/llm"
)

// A picture made for a chat (Talk's smart picker, "AI image"): one call to
// the person's image model as their Copilot turns choose it, under the
// organisation's AI policy (O8: off, or a list that leaves the model out,
// refuses it), the daily question limit counted. The picture goes back to
// the asking device, which seals it into the chat like any picture; the
// server keeps nothing of it, nor the words asked for.

// MaxPicturePrompt is the longest description of a picture to make.
const MaxPicturePrompt = 2_000

var (
	errNoImageModel = fault.New(409, "no_image_model", "Pictures are not set up")
	errPromptLarge  = fault.Invalid("prompt_too_long", "Describe the picture in at most 2,000 characters")
)

// Picture is a made picture, checked by the picture engine.
type Picture struct {
	Data   []byte
	Mime   string
	Width  int
	Height int
}

// MakePicture makes one picture from words, for a chat.
func (s *Service) MakePicture(ctx context.Context, p Person, prompt string) (Picture, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return Picture{}, errTaskEmpty
	}
	if utf8.RuneCountInString(prompt) > MaxPicturePrompt {
		return Picture{}, errPromptLarge
	}
	cfg, err := s.turnSettings(ctx, p, "", 0, 0)
	if err != nil {
		return Picture{}, err
	}
	// turnSettings has applied the policy to the chat models; the image
	// model is held to the same list here.
	model := cfg.pictureModel
	if model == "" {
		return Picture{}, errNoImageModel
	}
	if !cfg.policy.Allows(model) {
		return Picture{}, errNoImageModel
	}
	if err := s.allowMessage(ctx, p, cfg.lim); err != nil {
		return Picture{}, err
	}
	made, err := s.llm.Generate(ctx, llm.ImageRequest{Model: model, Prompt: prompt, Size: "1024x1024"})
	if err != nil {
		return Picture{}, err
	}
	if s.images == nil {
		return Picture{}, errNoEngine
	}
	// The picture engine alone decodes it: at most 1,920 pixels a side, small enough to seal into a chat.
	data, mime, err := s.images.Thumbnail(ctx, bytes.NewReader(made.Data), fullSide, fullSide)
	if err != nil {
		return Picture{}, err
	}
	info, err := s.images.Info(ctx, bytes.NewReader(data))
	if err != nil {
		return Picture{}, err
	}
	return Picture{Data: data, Mime: mime, Width: info.Width, Height: info.Height}, nil
}
