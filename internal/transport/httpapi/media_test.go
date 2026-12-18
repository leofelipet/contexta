package httpapi

import (
	"testing"

	"github.com/leofelipet/contexta/internal/providers/whatsapp/uazapi"
)

func TestMediaFileNameAndDisposition(t *testing.T) {
	t.Parallel()
	cases := []struct {
		media uazapi.MediaDownload
		name  string
		disp  string
	}{
		{uazapi.MediaDownload{MIMEType: "application/pdf", FileName: "../../etc/contrato.pdf"}, "contrato.pdf", "attachment"},
		{uazapi.MediaDownload{MIMEType: "image/jpeg"}, "arquivo.jpg", "inline"},
		{uazapi.MediaDownload{MIMEType: "image/svg+xml", FileName: "a.svg"}, "a.svg", "attachment"},
	}
	for _, tc := range cases {
		name := mediaFileName(tc.media)
		if name != tc.name && !(tc.media.FileName == "" && len(name) > len("arquivo")) {
			t.Errorf("mediaFileName(%+v) = %q, want %q", tc.media, name, tc.name)
		}
		if got := dispositionFor(tc.media.MIMEType); got != tc.disp {
			t.Errorf("dispositionFor(%q) = %q, want %q", tc.media.MIMEType, got, tc.disp)
		}
	}
}
