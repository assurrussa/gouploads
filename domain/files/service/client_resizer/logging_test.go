package clientresizer_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	clientresizer "github.com/assurrussa/gouploads/domain/files/service/client_resizer"
)

func TestArtifactDownloadWithOptionalLogger(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "artifact")
	}))
	defer server.Close()

	var logOutput bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logOutput, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for _, options := range [][]clientresizer.OptOptionsSetter{nil, {clientresizer.WithLogger(log)}} {
		client, err := clientresizer.New(clientresizer.NewClientOptions(server.Client(), server.URL, server.URL, options...))
		require.NoError(t, err)
		stream, err := client.DownloadFile(t.Context(), clientresizer.RequestDownload{
			TypeMedia: "video", Preset: "test", URL: server.URL + "/artifact",
		})
		require.NoError(t, err)
		body, err := io.ReadAll(stream.Body)
		require.NoError(t, stream.Body.Close())
		require.NoError(t, err)
		require.Equal(t, "artifact", string(body))
		if options == nil {
			require.Empty(t, logOutput.String())
		} else {
			require.Contains(t, logOutput.String(), "opened artifact stream")
		}
	}
}
