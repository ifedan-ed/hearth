package layoutcheck

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Converter draws an office file as a PDF: the test-time check of what
// Hearth writes (presentations here, reports in internal/reports/docx).
type Converter func(ctx context.Context, name string, data []byte) ([]byte, error)

// Gotenberg converts files of extension ext through Gotenberg's
// LibreOffice route at base.
func Gotenberg(base, ext string) Converter {
	return func(ctx context.Context, name string, data []byte) ([]byte, error) {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("files", name+"."+ext)
		if err != nil {
			return nil, err
		}
		_, _ = part.Write(data)
		_ = form.Close()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/forms/libreoffice/convert", &body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		pdf, err := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("gotenberg: %s: %s", resp.Status, pdf)
		}
		return pdf, err
	}
}

// X2T converts files of extension ext with Hearth Office's converter in
// container, which sees work as /work. One at a time: the converter is
// heavy.
func X2T(container, work, ext string) Converter {
	var mu sync.Mutex
	return func(ctx context.Context, name string, data []byte) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		in, out := filepath.Join(work, name+"."+ext), filepath.Join(work, name+".pdf")
		params := filepath.Join(work, name+".xml")
		defer os.Remove(in)
		defer os.Remove(out)
		defer os.Remove(params)
		if err := os.WriteFile(in, data, 0o644); err != nil {
			return nil, err
		}
		const bin = "/var/www/euro-office/documentserver/server/FileConverter/bin"
		xml := `<?xml version="1.0" encoding="utf-8"?><TaskQueueDataConvert><m_sFileFrom>/work/` + name + `.` + ext + `</m_sFileFrom>` +
			`<m_sFileTo>/work/` + name + `.pdf</m_sFileTo><m_nFormatTo>513</m_nFormatTo>` +
			`<m_sThemeDir>/var/www/euro-office/documentserver/sdkjs/slide/themes</m_sThemeDir>` +
			`<m_sAllFontsPath>` + bin + `/AllFonts.js</m_sAllFontsPath><m_bIsNoBase64>true</m_bIsNoBase64></TaskQueueDataConvert>`
		if err := os.WriteFile(params, []byte(xml), 0o644); err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, "docker", "exec", "-w", bin, "-e", "LD_LIBRARY_PATH="+bin, container, "./x2t", "/work/"+name+".xml")
		if output, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("x2t: %w: %s", err, output)
		}
		return os.ReadFile(out)
	}
}
