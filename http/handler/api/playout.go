package api

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
	apierrors "github.com/datarhei/core/v16/http/errors"
	"github.com/datarhei/core/v16/http/handler/util"
	"github.com/datarhei/core/v16/playout"
	"github.com/datarhei/core/v16/restream/app"

	"github.com/labstack/echo/v4"
)

// PlayoutStatus return the current playout status
// @Summary Get the current playout status
// @Description Get the current playout status of an input of a process
// @Tags v16.7.2
// @ID process-3-playout-status
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Success 200 {object} api.PlayoutStatus
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/status [get]
func (h *ProcessHandler) PlayoutStatus(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process:", id, "read") {
		return apierrors.Err(http.StatusForbidden, "")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	path := "/v1/status"

	response, err := h.request(http.MethodGet, addr, path, "", nil)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	if response.StatusCode == http.StatusOK {
		status := playout.Status{}

		err := json.Unmarshal(data, &status)
		if err != nil {
			return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
		}

		apistatus := api.PlayoutStatus{}
		apistatus.Unmarshal(status)

		return c.JSON(http.StatusOK, apistatus)
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

// PlayoutKeyframe returns the last keyframe
// @Summary Get the last keyframe
// @Description Get the last keyframe of an input of a process. The extension of the name determines the return type.
// @Tags v16.7.2
// @ID process-3-playout-keyframe
// @Produce image/jpeg
// @Produce image/png
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param name path string true "Any filename with an extension of .jpg or .png"
// @Success 200 {file} byte
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/keyframe/{name} [get]
func (h *ProcessHandler) PlayoutKeyframe(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	name := util.PathWildcardParam(c)
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process:", id, "read") {
		return apierrors.Err(http.StatusForbidden, "")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	path := "/v1/keyframe/last."

	if strings.HasSuffix(name, ".png") {
		path = path + "png"
	} else {
		path = path + "jpg"
	}

	response, err := h.request(http.MethodGet, addr, path, "", nil)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

// PlayoutEncodeErrorframe encodes the errorframe
// @Summary Encode the errorframe
// @Description Immediately encode the errorframe (if available and looping)
// @Tags v16.7.2
// @ID process-3-playout-errorframencode
// @Produce text/plain
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Success 204 {string} string
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/errorframe/encode [get]
func (h *ProcessHandler) PlayoutEncodeErrorframe(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process:", id, "write") {
		return apierrors.Err(http.StatusForbidden, "")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	path := "/v1/errorframe/encode"

	response, err := h.request(http.MethodGet, addr, path, "", nil)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

// PlayoutSetErrorframe sets an errorframe
// @Summary Upload an error frame
// @Description Upload an error frame which will be encoded immediately
// @Tags v16.7.2
// @ID process-3-playout-errorframe
// @Produce text/plain
// @Produce json
// @Accept application/octet-stream
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param name path string true "Any filename with a suitable extension"
// @Param image body []byte true "Image to be used a error frame"
// @Success 204 {string} string
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/errorframe/{name} [post]
func (h *ProcessHandler) PlayoutSetErrorframe(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process:", id, "write") {
		return apierrors.Err(http.StatusForbidden, "")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	data, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return apierrors.Err(http.StatusBadRequest, "", "failed to read request body: %s", err.Error())
	}

	path := "/v1/errorframe.jpg"

	response, err := h.request(http.MethodPut, addr, path, "application/octet-stream", data)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err = io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

// PlayoutReopenInput closes the current input stream
// @Summary Close the current input stream
// @Description Close the current input stream such that it will be automatically re-opened
// @Tags v16.7.2
// @ID process-3-playout-reopen-input
// @Produce plain
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Success 200 {string} string
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/reopen [get]
func (h *ProcessHandler) PlayoutReopenInput(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process:", id, "write") {
		return apierrors.Err(http.StatusForbidden, "Forbidden")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	path := "/v1/reopen"

	response, err := h.request(http.MethodGet, addr, path, "", nil)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

// PlayoutSetStream replaces the current stream
// @Summary Switch to a new stream
// @Description Replace the current stream with the one from the given URL. The switch will only happen if the stream parameters match.
// @Tags v16.7.2
// @ID process-3-playout-stream
// @Produce text/plain
// @Produce json
// @Accept text/plain
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param url body string true "URL of the new stream"
// @Success 204 {string} string
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/stream [put]
func (h *ProcessHandler) PlayoutSetStream(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process:", id, "write") {
		return apierrors.Err(http.StatusForbidden, "")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	data, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return apierrors.Err(http.StatusBadRequest, "", "failed to read request body: %s", err.Error())
	}

	path := "/v1/stream"

	response, err := h.request(http.MethodPut, addr, path, "text/plain", data)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err = io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

// PlayoutLoop starts or stops looping an input
// @Summary Start or stop looping an input
// @Description Start or stop looping the GOP and the audio of an input on request, e.g. during maintenance of the camera. The loop can end by itself after a timeout.
// @Tags v16.?.?
// @ID process-3-playout-loop
// @Accept json
// @Produce text/plain
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param domain query string false "Process domain"
// @Param command body api.PlayoutLoopCommand true "Loop command"
// @Success 204 {string} string
// @Failure 400 {object} apierrors.Error
// @Failure 403 {object} apierrors.Error
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/process/{id}/playout/{inputid}/loop [put]
func (h *ProcessHandler) PlayoutLoop(c echo.Context) error {
	id := util.PathParam(c, "id")
	inputid := util.PathParam(c, "inputid")
	user := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(user, domain, "process", id, "write") {
		return apierrors.Err(http.StatusForbidden, "")
	}

	var command api.PlayoutLoopCommand

	if err := util.ShouldBindJSON(c, &command); err != nil {
		return apierrors.Err(http.StatusBadRequest, "", "invalid JSON: %s", err.Error())
	}

	var path string

	switch command.Command {
	case "start":
		path = "/v1/loop/start"
		if command.Timeout > 0 {
			path += "?timeout=" + strconv.FormatUint(command.Timeout, 10)
		}
	case "stop":
		path = "/v1/loop/stop"
	default:
		return apierrors.Err(http.StatusBadRequest, "", "unknown command provided: known commands are: start, stop")
	}

	tid := app.ProcessID{
		ID:     id,
		Domain: domain,
	}

	addr, err := h.restream.GetPlayout(tid, inputid)
	if err != nil {
		return apierrors.Err(http.StatusNotFound, "", "unknown process or input: %s", err.Error())
	}

	response, err := h.request(http.MethodGet, addr, path, "", nil)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	defer response.Body.Close()

	// Read the whole response
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
	}

	return c.Blob(response.StatusCode, response.Header.Get("content-type"), data)
}

func (h *ProcessHandler) request(method, addr, path, contentType string, data []byte) (*http.Response, error) {
	endpoint := "http://" + addr + path

	body := bytes.NewBuffer(data)

	request, err := http.NewRequest(method, endpoint, body)
	if err != nil {
		return nil, err
	}

	request.Header.Set("Content-Type", contentType)

	// Submit the request
	client := &http.Client{
		Timeout: time.Duration(10) * time.Second,
	}

	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}

	return response, nil
}
