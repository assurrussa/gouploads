package host

import (
	"errors"
	"net/http"

	client "github.com/assurrussa/gouploads/domain/files/service/client_resizer"
	submission "github.com/assurrussa/gouploads/domain/files/usecases/command/send_resize_file"
)

// These aliases expose the processor's existing wire contract without
// requiring callers to depend on GoUploads domain packages.
type (
	MediaResizerClient      = client.Service
	MediaResizerRequest     = client.Request
	MediaResizerJobRequest  = client.JobRequest
	MediaResizerDownload    = client.RequestDownload
	MediaResizerArtifact    = client.JobArtifact
	MediaResizerPreset      = submission.Preset
	MediaResizerPresetImage = submission.PresetPreview
	MediaResizerPayload     = submission.Payload
	MediaResizerSource      = submission.Source
)

// MediaResizerClientOptions configures an optional standalone processor client.
// The host owns both HTTP clients and should bound total request/transfer time.
type MediaResizerClientOptions struct {
	HTTP, Artifacts        *http.Client
	ImageURL, VideoURL     string
	ImageToken, VideoToken string
	Logger                 Logger
}

// NewMediaResizerClient uses GoUploads' processor protocol without enabling a
// worker, starting a service, or changing the application's upload mode.
func NewMediaResizerClient(opts MediaResizerClientOptions) (*MediaResizerClient, error) {
	if opts.HTTP == nil {
		return nil, errors.New("media resizer requires an API HTTP client")
	}
	options := []client.OptOptionsSetter{
		client.WithLogger(opts.Logger),
		client.WithImageResizerToken(opts.ImageToken),
		client.WithVideoResizerToken(opts.VideoToken),
	}
	if opts.Artifacts != nil {
		options = append(options, client.WithArtifactClient(mediaResizerNoRedirect(opts.Artifacts)))
	}
	return client.New(client.NewClientOptions(mediaResizerNoRedirect(opts.HTTP), opts.ImageURL, opts.VideoURL, options...))
}

func mediaResizerNoRedirect(client *http.Client) *http.Client {
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cloned
}

// MarshalMediaResizerPayload uses the same protocol and field encoding as
// the built-in GoUploads processing pipeline.
func MarshalMediaResizerPayload(payload MediaResizerPayload) ([]byte, error) {
	return submission.MarshalPayload(payload)
}
