package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/runner"
	"golang.org/x/net/websocket"
)

var (
	validWebRTCSessionRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,64}$`)
	fallbackJPEGBytes    []byte
)

func init() {
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 16, G: 24, B: 32, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70})
	fallbackJPEGBytes = buf.Bytes()
}

func (a *application) captureComputerFrame(ctx context.Context, workspaceID, runnerID string) (raw []byte, mime string, fallback bool) {
	if strings.TrimSpace(runnerID) != "" && a.runners != nil {
		payload, _ := json.Marshal(map[string]any{"op": "screenshot"})
		if batch, err := a.runners.dispatch(ctx, strings.TrimSpace(runnerID), runner.JobAssignment{
			Kind:        "computer_action",
			WorkspaceID: workspaceID,
			Text:        string(payload),
		}, nil); err == nil && len(batch.Data) > 0 {
			var shot computeruse.ScreenshotResult
			if json.Unmarshal(batch.Data, &shot) == nil && shot.DataBase64 != "" {
				if decoded, dErr := base64.StdEncoding.DecodeString(shot.DataBase64); dErr == nil && len(decoded) > 0 {
					m := strings.TrimSpace(shot.MimeType)
					if m == "" {
						m = "image/png"
					}
					return decoded, m, false
				}
			}
		}
	}
	if a.computer != nil {
		if shot, err := a.computer.Screenshot(ctx); err == nil && shot.DataBase64 != "" {
			if decoded, dErr := base64.StdEncoding.DecodeString(shot.DataBase64); dErr == nil && len(decoded) > 0 {
				m := strings.TrimSpace(shot.MimeType)
				if m == "" {
					m = "image/png"
				}
				return decoded, m, false
			}
		}
	}
	return fallbackJPEGBytes, "image/jpeg", true
}

func (a *application) computerStreamHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	fps := 3
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("fps"))); err == nil {
		if v >= 1 && v <= 15 {
			fps = v
		}
	}
	maxFrames := 0
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("max_frames"))); err == nil && v > 0 && v <= 600 {
		maxFrames = v
	}
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))

	if a.computer != nil && runnerID == "" && !a.computer.Policy().AllowScreenshot {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "Captura de tela bloqueada pela política de Computer Use.")
		return
	}

	const boundary = "ciattoframe"
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+boundary)
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	flusher, _ := w.(http.Flusher)

	interval := time.Second / time.Duration(fps)
	for count := 0; maxFrames == 0 || count < maxFrames; count++ {
		if r.Context().Err() != nil {
			return
		}
		frameCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		raw, mime, _ := a.captureComputerFrame(frameCtx, who.workspace, runnerID)
		cancel()

		header := fmt.Sprintf("--%s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", boundary, mime, len(raw))
		if _, err := w.Write([]byte(header)); err != nil {
			return
		}
		if _, err := w.Write(raw); err != nil {
			return
		}
		if _, err := w.Write([]byte("\r\n")); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
		if maxFrames > 0 && count+1 >= maxFrames {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(interval):
		}
	}
}

func (a *application) authenticateWSOrCookie(r *http.Request) (actor, bool, error) {
	if who, err := a.authenticate(r); err == nil {
		return who, true, nil
	}
	if who, err := a.authenticateMobile(r); err == nil {
		return who, false, nil
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("token")); tok != "" {
		if who, _, err := a.authenticateLocalAPIToken(r.Context(), tok); err == nil {
			return who, false, nil
		}
	}
	return actor{}, false, errUnauthorized
}

var errUnauthorized = fmt.Errorf("unauthorized")

func (a *application) computerWSHTTP(w http.ResponseWriter, r *http.Request) {
	who, viaCookie, err := a.authenticateWSOrCookie(r)
	if err != nil {
		writeActorError(w, err)
		return
	}
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))

	srv := websocket.Server{
		Handshake: func(_ *websocket.Config, req *http.Request) error {
			if viaCookie {
				origin := strings.TrimSpace(req.Header.Get("Origin"))
				if origin != "" && !strings.Contains(strings.ToLower(origin), strings.ToLower(strings.Split(req.Host, ":")[0])) {
					return fmt.Errorf("origin mismatch")
				}
			}
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			defer ws.Close()
			// Push initial frame immediately so clients render right away.
			fCtx, fCancel := context.WithTimeout(ws.Request().Context(), 3*time.Second)
			raw, mime, fallback := a.captureComputerFrame(fCtx, who.workspace, runnerID)
			fCancel()
			_ = websocket.JSON.Send(ws, map[string]any{
				"type":        "frame",
				"mime_type":   mime,
				"data_base64": base64.StdEncoding.EncodeToString(raw),
				"fallback":    fallback,
				"at":          time.Now().UTC().Format(time.RFC3339Nano),
			})

			for {
				var msg struct {
					Type    string `json:"type"`
					X       int    `json:"x"`
					Y       int    `json:"y"`
					Text    string `json:"text"`
					Key     string `json:"key"`
					AppName string `json:"app_name"`
				}
				if err := websocket.JSON.Receive(ws, &msg); err != nil {
					return
				}
				switch strings.ToLower(strings.TrimSpace(msg.Type)) {
				case "ping":
					_ = websocket.JSON.Send(ws, map[string]any{"type": "pong", "at": time.Now().UTC().Format(time.RFC3339Nano)})
				case "frame":
					c, cancel := context.WithTimeout(ws.Request().Context(), 3*time.Second)
					b, m, fb := a.captureComputerFrame(c, who.workspace, runnerID)
					cancel()
					_ = websocket.JSON.Send(ws, map[string]any{
						"type":        "frame",
						"mime_type":   m,
						"data_base64": base64.StdEncoding.EncodeToString(b),
						"fallback":    fb,
						"at":          time.Now().UTC().Format(time.RFC3339Nano),
					})
				case "click", "move", "type", "key", "open_app", "active_window":
					actName := strings.ToLower(strings.TrimSpace(msg.Type))
					if actName == "move" {
						actName = "click"
					}
					actReq := computeruse.ActionRequest{
						Action:  actName,
						X:       msg.X,
						Y:       msg.Y,
						Text:    msg.Text,
						Key:     msg.Key,
						AppName: msg.AppName,
					}
					if runnerID != "" && a.runners != nil {
						payload, _ := json.Marshal(map[string]any{"op": "action", "request": actReq})
						if _, dErr := a.runners.dispatch(ws.Request().Context(), runnerID, runner.JobAssignment{
							Kind: "computer_action", WorkspaceID: who.workspace, Text: string(payload),
						}, nil); dErr != nil {
							_ = websocket.JSON.Send(ws, map[string]any{"type": "error", "message": dErr.Error()})
							continue
						}
						_ = websocket.JSON.Send(ws, map[string]any{"type": "ack", "action": actName, "runner_id": runnerID})
						continue
					}
					if a.computer == nil {
						_ = websocket.JSON.Send(ws, map[string]any{"type": "error", "message": "computer use unavailable"})
						continue
					}
					res, aErr := a.computer.PerformAction(ws.Request().Context(), actReq)
					if aErr != nil {
						_ = websocket.JSON.Send(ws, map[string]any{"type": "error", "message": aErr.Error()})
						continue
					}
					_ = websocket.JSON.Send(ws, map[string]any{"type": "ack", "action": actName, "output": res.Output})
				default:
					_ = websocket.JSON.Send(ws, map[string]any{"type": "error", "message": "unknown control message"})
				}
			}
		},
	}
	srv.ServeHTTP(w, r)
}

func (a *application) webrtcSignalPostHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if !validWebRTCSessionRe.MatchString(sessionID) {
		writeError(w, http.StatusBadRequest, "INVALID_SESSION", "ID de sessão WebRTC inválido.")
		return
	}
	var in struct {
		SenderRole string          `json:"sender_role"`
		SignalType string          `json:"signal_type"`
		Payload    json.RawMessage `json:"payload"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	role := strings.TrimSpace(in.SenderRole)
	sigType := strings.TrimSpace(in.SignalType)
	if role == "" || sigType == "" {
		apiError(w, errInvalid)
		return
	}
	payload := in.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	var seq int64
	var created time.Time
	err := a.db.pool.QueryRow(r.Context(), `
INSERT INTO bot_webrtc_signals(workspace_id,session_id,sender_role,signal_type,payload)
VALUES($1,$2,$3,$4,$5)
RETURNING seq,created_at`,
		who.workspace, sessionID, role, sigType, payload).Scan(&seq, &created)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"session_id":  sessionID,
		"seq":         seq,
		"sender_role": role,
		"signal_type": sigType,
		"created_at":  created,
	})
}

func (a *application) webrtcSignalsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if !validWebRTCSessionRe.MatchString(sessionID) {
		writeError(w, http.StatusBadRequest, "INVALID_SESSION", "ID de sessão WebRTC inválido.")
		return
	}
	sinceSeq, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("since_seq")), 10, 64)
	rows, err := a.db.pool.Query(r.Context(), `
SELECT seq,sender_role,signal_type,payload,created_at
FROM bot_webrtc_signals
WHERE workspace_id=$1 AND session_id=$2 AND seq>$3
ORDER BY seq ASC LIMIT 100`, who.workspace, sessionID, sinceSeq)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	signals := []map[string]any{}
	for rows.Next() {
		var seq int64
		var role, sigType string
		var payload json.RawMessage
		var created time.Time
		if rows.Scan(&seq, &role, &sigType, &payload, &created) == nil {
			signals = append(signals, map[string]any{
				"seq":         seq,
				"sender_role": role,
				"signal_type": sigType,
				"payload":     payload,
				"created_at":  created,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": sessionID, "signals": signals})
}
