package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jpporta/ticket-control/internal/apperr"
	"github.com/jpporta/ticket-control/internal/clock"
	"github.com/jpporta/ticket-control/internal/letter"
	"github.com/jpporta/ticket-control/internal/link"
	"github.com/jpporta/ticket-control/internal/list"
	"github.com/jpporta/ticket-control/internal/printer"
	"github.com/jpporta/ticket-control/internal/repository/adapter"
	"github.com/jpporta/ticket-control/internal/schedule"
	"github.com/jpporta/ticket-control/internal/service"
	"github.com/jpporta/ticket-control/internal/task"
)

type Handlers struct {
	svcs     *service.Services
	users    adapter.User
	access   adapter.Access
	printer  *printer.Printer
	schedule *schedule.Service
}

type ctxKey string

const (
	ctxKeyUserID   ctxKey = "userId"
	ctxKeyUserName ctxKey = "userName"
)

// --- task ---

type createTaskReq struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Priority    int32  `json:"priority,omitempty"`
}

func (h *Handlers) createTask(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(ctxKeyUserID).(int32)
	var req createTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: %v", apperr.ErrInvalidInput, err))
		return
	}
	if req.Priority == 0 {
		req.Priority = 1
	}
	id, err := h.svcs.Task.CreateTask(r.Context(), task.CreateParams{
		Title:       req.Title,
		Description: req.Description,
		Priority:    req.Priority,
	}, userID)
	if err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int32{"id": id})
}

func (h *Handlers) doneTask(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(ctxKeyUserID).(int32)
	taskID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: %v", apperr.ErrInvalidInput, err))
		return
	}
	if err := h.svcs.Task.MarkTaskAsDone(r.Context(), int32(taskID), userID); err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handlers) getOpenTasks(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(ctxKeyUserID).(int32)
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 {
		limit = 10
	}
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page < 0 {
		page = 0
	}
	tasks, err := h.svcs.Task.GetOpenTasks(r.Context(), userID, limit, page)
	if err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

// --- list ---

type createListReq struct {
	Title string `json:"title"`
	Items string `json:"items"`
}

func listItems(items string) []string {
	var result []string
	for _, item := range strings.Split(items, "\n") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}

func (h *Handlers) createList(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(ctxKeyUserID).(int32)
	userName := r.Context().Value(ctxKeyUserName).(string)
	var req createListReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: %v", apperr.ErrInvalidInput, err))
		return
	}
	items := listItems(req.Items)
	if len(items) == 0 {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}
	id, err := h.svcs.List.CreateList(r.Context(), list.CreateParams{
		Title: req.Title,
		Items: items,
	}, userName, userID)
	if err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int32{"id": id})
}

// --- letter ---

type createLetterReq struct {
	Title    string `json:"title,omitempty"`
	Content  string `json:"content"`
	To       string `json:"to,omitempty"`
	ToLabel  string `json:"to_label,omitempty"`
	From     string `json:"from,omitempty"`
	SignOff  string `json:"sign_off,omitempty"`
	Date     string `json:"date,omitempty"`
	Font     string `json:"font,omitempty"`
	FontSize string `json:"font_size,omitempty"`
	Align    string `json:"align,omitempty"`
}

func (h *Handlers) createLetter(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(ctxKeyUserID).(int32)
	userName := r.Context().Value(ctxKeyUserName).(string)
	var req createLetterReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: %v", apperr.ErrInvalidInput, err))
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}
	id, err := h.svcs.Letter.CreateLetter(r.Context(), letter.CreateParams{
		Title:    req.Title,
		Content:  req.Content,
		To:       req.To,
		ToLabel:  req.ToLabel,
		From:     req.From,
		SignOff:  req.SignOff,
		Date:     req.Date,
		Font:     req.Font,
		FontSize: req.FontSize,
		Justify:  req.Align != "left" && req.Align != "center",
	}, userName, userID)
	if err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int32{"id": id})
}

// --- link ---

type createLinkReq struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

func (h *Handlers) createLink(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(ctxKeyUserID).(int32)
	userName := r.Context().Value(ctxKeyUserName).(string)
	var req createLinkReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: %v", apperr.ErrInvalidInput, err))
		return
	}
	id, err := h.svcs.Link.CreateLink(r.Context(), link.CreateParams{
		Title: req.Title,
		URL:   req.URL,
	}, userName, userID)
	if err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int32{"id": id})
}

func (h *Handlers) getLink(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: %v", apperr.ErrInvalidInput, err))
		return
	}
	url, err := h.svcs.Link.GetLink(r.Context(), int32(id))
	if err != nil {
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
}

// --- printer ---

const (
	maxTextUploadSize  = 8 << 10  // 8 KiB is far more than an 80mm line ever needs
	maxImageUploadSize = 12 << 20 // 12 MiB compressed input
	maxImagesUploadSize = 64 << 20 // 64 MiB total multipart body
	maxImagePixels     = 20_000_000
	maxImageParts      = 20
)

// printImage accepts the raw image bytes from an Apple Shortcut. The Shortcut
// should convert iPhone photos to JPEG first; Go's standard library does not
// decode HEIC.
func (h *Handlers) printImage(w http.ResponseWriter, r *http.Request) {
	body := http.MaxBytesReader(w, r.Body, maxImageUploadSize)
	data, err := io.ReadAll(body)
	if err != nil {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}

	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > maxImagePixels {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}

	if err := h.printer.PrintImage(img); err != nil {
		if errors.Is(err, printer.ErrPrinterOffline) {
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
			return
		}
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "printed"})
}

// printImages accepts multipart/form-data with repeated "images" file parts
// and prints them sequentially over a single printer connection. All images
// are validated before any printing begins.
func (h *Handlers) printImages(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	_, params, err := mime.ParseMediaType(ct)
	if err != nil {
		httperrWrite(w, r, fmt.Errorf("%w: invalid Content-Type", apperr.ErrInvalidInput))
		return
	}
	boundary, ok := params["boundary"]
	if !ok {
		httperrWrite(w, r, fmt.Errorf("%w: missing boundary", apperr.ErrInvalidInput))
		return
	}

	body := http.MaxBytesReader(w, r.Body, maxImagesUploadSize)
	mr := multipart.NewReader(body, boundary)

	// Collect and validate all parts first.
	type namedImage struct {
		name string
		img  image.Image
	}
	var images []namedImage
	for i := 0; ; i++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			httperrWrite(w, r, fmt.Errorf("%w: multipart read: %v", apperr.ErrInvalidInput, err))
			return
		}

		// Validate field name.
		if part.FormName() != "images" {
			httperrWrite(w, r, fmt.Errorf("%w: unexpected field %q, want \"images\"", apperr.ErrInvalidInput, part.FormName()))
			return
		}

		if i >= maxImageParts {
			httperrWrite(w, r, fmt.Errorf("%w: too many images (max %d)", apperr.ErrInvalidInput, maxImageParts))
			return
		}

		data, err := io.ReadAll(part)
		if err != nil {
			httperrWrite(w, r, fmt.Errorf("%w: read part: %v", apperr.ErrInvalidInput, err))
			return
		}

		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > maxImagePixels {
			httperrWrite(w, r, fmt.Errorf("%w: image %d invalid dimensions", apperr.ErrInvalidInput, i))
			return
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			httperrWrite(w, r, fmt.Errorf("%w: image %d decode failed", apperr.ErrInvalidInput, i))
			return
		}
		images = append(images, namedImage{name: part.FileName(), img: img})
	}

	if len(images) == 0 {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}

	rawImages := make([]image.Image, len(images))
	for i, ni := range images {
		rawImages[i] = ni.img
	}

	if err := h.printer.PrintImages(rawImages); err != nil {
		if errors.Is(err, printer.ErrPrinterOffline) {
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
			return
		}
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "printed", "count": len(images)})
}

// printText accepts raw text in the request body (no JSON envelope — built for
// Apple Shortcuts sending a plain body) and prints it as-is, including any
// blank-line padding, with no header or metadata. Nothing is persisted.
func (h *Handlers) printText(w http.ResponseWriter, r *http.Request) {
	body := http.MaxBytesReader(w, r.Body, maxTextUploadSize)
	text, err := io.ReadAll(body)
	if err != nil {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}
	if len(bytes.TrimSpace(text)) == 0 {
		httperrWrite(w, r, apperr.ErrInvalidInput)
		return
	}

	if err := h.printer.PrintText(string(text)); err != nil {
		if errors.Is(err, printer.ErrPrinterOffline) {
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
			return
		}
		httperrWrite(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "printed"})
}

func (h *Handlers) togglePrinter(w http.ResponseWriter, r *http.Request) {
	h.printer.Toggle(!h.printer.Enabled)
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": h.printer.Enabled})
}

func (h *Handlers) healthCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
		"now":    clock.Now().Format(time.RFC3339),
	})
}
