package externalconsumer_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/assurrussa/gouploads/host"
)

func TestMediaResizerClientWithoutDriverPackages(t *testing.T) {
	t.Parallel()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/redirect" {
			http.Redirect(w, request, server.URL+"/artifact", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "private artifact")
	}))
	defer server.Close()

	client, err := host.NewMediaResizerClient(host.MediaResizerClientOptions{
		HTTP: server.Client(), Artifacts: server.Client(), ImageURL: server.URL, VideoURL: server.URL,
	})
	require.NoError(t, err)
	result, err := client.DownloadFile(t.Context(), host.MediaResizerDownload{
		Preset: "demo", TypeMedia: "video", URL: server.URL + "/artifact",
	})
	require.NoError(t, err)
	content, err := io.ReadAll(result.Body)
	require.NoError(t, result.Body.Close())
	require.NoError(t, err)
	require.Equal(t, "private artifact", string(content))
	_, err = client.DownloadFile(t.Context(), host.MediaResizerDownload{
		Preset: "demo", TypeMedia: "video", URL: server.URL + "/redirect",
	})
	require.ErrorContains(t, err, "unexpected status 302")
}
