package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	tosapp "github.com/LuYifei2011/tos-app-kit/go"
)

type apiError struct {
	status int
	code   string
}

func (e *apiError) Error() string { return e.code }

// This read-only endpoint is also used by batch-rename. A different business API
// can provide its own verifier; every operation must still enforce its permissions.
func verifySession(client *http.Client) tosapp.SessionVerifier {
	return func(ctx context.Context, credentials tosapp.Credentials) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8181/v2/fileManage/homeList", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		if err := credentials.Apply(req.Header); err != nil {
			return err
		}
		res, err := client.Do(req)
		if err != nil {
			return &apiError{503, "PLATFORM_UNAVAILABLE"}
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case 401:
			return &apiError{401, "SESSION_EXPIRED"}
		case 403:
			return &apiError{403, "PLATFORM_DENIED"}
		case 200:
		default:
			return &apiError{502, "PLATFORM_RESPONSE_INVALID"}
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
		if err != nil || len(data) > 1<<20 {
			return &apiError{502, "PLATFORM_RESPONSE_INVALID"}
		}
		var payload struct {
			Login *bool `json:"is_login"`
			Code  *bool `json:"code"`
		}
		if json.Unmarshal(data, &payload) != nil || payload.Login == nil || payload.Code == nil {
			return &apiError{502, "PLATFORM_RESPONSE_INVALID"}
		}
		if !*payload.Login {
			return &apiError{401, "SESSION_EXPIRED"}
		}
		if !*payload.Code {
			return &apiError{403, "PLATFORM_DENIED"}
		}
		return nil
	}
}

// TOS fileDownload expects one URL-encoded absolute path, with spaces as %20.
func (a *application) downloadFile(r *http.Request, filename string, size int64) (io.ReadCloser, error) {
	credentials, err := tosapp.ReadCredentials(r)
	if err != nil {
		return nil, err
	}
	target := "http://127.0.0.1:8181/v2/fileManage/fileDownload?paths=" + strings.ReplaceAll(url.QueryEscape(filename), "+", "%20")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if err := credentials.Apply(req.Header); err != nil {
		return nil, err
	}
	if username, err := r.Cookie("userName"); err == nil {
		req.AddCookie(username)
	}
	req.Header.Set("Accept-Encoding", "identity")
	res, err := a.downloadClient.Do(req)
	if err != nil {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return nil, &apiError{503, "FILE_SERVICE_UNAVAILABLE"}
	}
	switch res.StatusCode {
	case http.StatusOK:
		media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		disposition, _, _ := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
		if enc := res.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
			err = &apiError{502, "FILE_UPSTREAM_INVALID"}
		} else if disposition != "attachment" && (media == "text/html" || media == "application/json" || strings.HasSuffix(media, "+json")) {
			err = &apiError{502, "FILE_UPSTREAM_INVALID"}
		} else if res.ContentLength >= 0 && res.ContentLength != size {
			err = &apiError{409, "FILE_CHANGED"}
		}
	case http.StatusUnauthorized:
		err = &apiError{401, "TOS_SESSION_EXPIRED"}
	case http.StatusForbidden:
		err = &apiError{409, "FILE_ACCESS_DENIED"}
	case http.StatusNotFound:
		err = &apiError{404, "FILE_NOT_FOUND"}
	default:
		err = &apiError{502, "FILE_UPSTREAM_INVALID"}
	}
	if err != nil {
		res.Body.Close()
		return nil, err
	}
	return res.Body, nil
}

func writeFailure(w http.ResponseWriter, err error) {
	status, code := 503, "PLATFORM_UNAVAILABLE"
	var failure *apiError
	switch {
	case errors.Is(err, context.Canceled):
		status, code = 408, "CANCELLED"
	case errors.Is(err, context.DeadlineExceeded):
		status, code = 504, "REQUEST_TIMEOUT"
	case errors.Is(err, tosapp.ErrInvalidCredentials):
		status, code = 401, "AUTH_HEADERS_INVALID"
	case errors.Is(err, tosapp.ErrOriginMismatch):
		status, code = 403, "ORIGIN_MISMATCH"
	case errors.As(err, &failure):
		status, code = failure.status, failure.code
	}
	tosapp.WriteJSON(w, status, map[string]string{"code": code})
}
