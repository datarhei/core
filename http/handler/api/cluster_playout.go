package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/datarhei/core/v16/cluster/node"
	"github.com/datarhei/core/v16/http/api"
	apierrors "github.com/datarhei/core/v16/http/errors"
	"github.com/datarhei/core/v16/http/handler/util"
	"github.com/datarhei/core/v16/restream/app"

	"github.com/labstack/echo/v4"
)

// playoutNode checks the access to the process and returns the process ID and the ID of the node
// where the process is deployed.
func (h *ClusterHandler) playoutNode(c echo.Context, action string) (app.ProcessID, string, error) {
	id := util.PathParam(c, "id")
	ctxuser := util.DefaultContext(c, "user", "")
	domain := util.DefaultQuery(c, "domain", "")

	if !h.iam.Enforce(ctxuser, domain, "process", id, action) {
		return app.ProcessID{}, "", apierrors.Err(http.StatusForbidden, "")
	}

	pid := app.NewProcessID(id, domain)

	nodeid, err := h.cluster.Store().ProcessGetNode(pid)
	if err != nil {
		return pid, "", apierrors.Err(http.StatusNotFound, "", "process not found: %s in domain '%s'", pid.ID, pid.Domain)
	}

	return pid, nodeid, nil
}

// playoutError converts an error from a node into an API error
func playoutError(err error) error {
	if cerr, ok := err.(apierrors.Error); ok {
		return cerr
	}

	if errors.Is(err, node.ErrNodeNotFound) {
		return apierrors.Err(http.StatusNotFound, "", "%s", err.Error())
	}

	return apierrors.Err(http.StatusInternalServerError, "", "%s", err.Error())
}

// PlayoutStatus returns the current playout status of a process in the cluster
// @Summary Get the current playout status
// @Description Get the current playout status of an input of a process in the cluster
// @Tags v16.?.?
// @ID cluster-3-playout-status
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param domain query string false "Process domain"
// @Success 200 {object} api.PlayoutStatus
// @Failure 403 {object} apierrors.Error
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/cluster/process/{id}/playout/{inputid}/status [get]
func (h *ClusterHandler) PlayoutStatus(c echo.Context) error {
	inputid := util.PathParam(c, "inputid")

	pid, nodeid, err := h.playoutNode(c, "read")
	if err != nil {
		return err
	}

	status, err := h.proxy.PlayoutStatus(nodeid, pid, inputid)
	if err != nil {
		return playoutError(err)
	}

	return c.JSON(http.StatusOK, status)
}

// PlayoutKeyframe returns the last keyframe of a process in the cluster
// @Summary Get the last keyframe
// @Description Get the last keyframe of an input of a process in the cluster. The extension of the name determines the return type.
// @Tags v16.?.?
// @ID cluster-3-playout-keyframe
// @Produce image/jpeg
// @Produce image/png
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param name path string true "Any filename with an extension of .jpg or .png"
// @Param domain query string false "Process domain"
// @Success 200 {file} byte
// @Failure 403 {object} apierrors.Error
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/cluster/process/{id}/playout/{inputid}/keyframe/{name} [get]
func (h *ClusterHandler) PlayoutKeyframe(c echo.Context) error {
	inputid := util.PathParam(c, "inputid")
	name := util.PathWildcardParam(c)

	pid, nodeid, err := h.playoutNode(c, "read")
	if err != nil {
		return err
	}

	data, err := h.proxy.PlayoutKeyframe(nodeid, pid, inputid, name)
	if err != nil {
		return playoutError(err)
	}

	contentType := "image/jpeg"
	if strings.HasSuffix(name, ".png") {
		contentType = "image/png"
	}

	return c.Blob(http.StatusOK, contentType, data)
}

// PlayoutEncodeErrorframe encodes the errorframe of a process in the cluster
// @Summary Encode the errorframe
// @Description Immediately encode the errorframe (if available and looping) of an input of a process in the cluster
// @Tags v16.?.?
// @ID cluster-3-playout-errorframencode
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param domain query string false "Process domain"
// @Success 204 {string} string
// @Failure 403 {object} apierrors.Error
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/cluster/process/{id}/playout/{inputid}/errorframe/encode [get]
func (h *ClusterHandler) PlayoutEncodeErrorframe(c echo.Context) error {
	inputid := util.PathParam(c, "inputid")

	pid, nodeid, err := h.playoutNode(c, "write")
	if err != nil {
		return err
	}

	if err := h.proxy.PlayoutErrorframeEncode(nodeid, pid, inputid); err != nil {
		return playoutError(err)
	}

	return c.NoContent(http.StatusNoContent)
}

// PlayoutSetErrorframe sets an errorframe of a process in the cluster
// @Summary Upload an error frame
// @Description Upload an error frame for an input of a process in the cluster, which will be encoded immediately
// @Tags v16.?.?
// @ID cluster-3-playout-errorframe
// @Produce json
// @Accept application/octet-stream
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param name path string true "Any filename with a suitable extension"
// @Param domain query string false "Process domain"
// @Param image body []byte true "Image to be used a error frame"
// @Success 204 {string} string
// @Failure 403 {object} apierrors.Error
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/cluster/process/{id}/playout/{inputid}/errorframe/{name} [post]
func (h *ClusterHandler) PlayoutSetErrorframe(c echo.Context) error {
	inputid := util.PathParam(c, "inputid")
	name := util.PathWildcardParam(c)

	pid, nodeid, err := h.playoutNode(c, "write")
	if err != nil {
		return err
	}

	if err := h.proxy.PlayoutSetErrorframe(nodeid, pid, inputid, name, c.Request().Body); err != nil {
		return playoutError(err)
	}

	return c.NoContent(http.StatusNoContent)
}

// PlayoutReopenInput closes the current input stream of a process in the cluster
// @Summary Close the current input stream
// @Description Close the current input stream of an input of a process in the cluster, such that it will be automatically re-opened
// @Tags v16.?.?
// @ID cluster-3-playout-reopen-input
// @Produce json
// @Param id path string true "Process ID"
// @Param inputid path string true "Process Input ID"
// @Param domain query string false "Process domain"
// @Success 204 {string} string
// @Failure 403 {object} apierrors.Error
// @Failure 404 {object} apierrors.Error
// @Failure 500 {object} apierrors.Error
// @Security ApiKeyAuth
// @Router /api/v3/cluster/process/{id}/playout/{inputid}/reopen [get]
func (h *ClusterHandler) PlayoutReopenInput(c echo.Context) error {
	inputid := util.PathParam(c, "inputid")

	pid, nodeid, err := h.playoutNode(c, "write")
	if err != nil {
		return err
	}

	if err := h.proxy.PlayoutReopenInput(nodeid, pid, inputid); err != nil {
		return playoutError(err)
	}

	return c.NoContent(http.StatusNoContent)
}

// PlayoutLoop starts or stops looping an input of a process in the cluster
// @Summary Start or stop looping an input
// @Description Start or stop looping the GOP and the audio of an input of a process in the cluster on request, e.g. during maintenance of the camera. The loop can end by itself after a timeout.
// @Tags v16.?.?
// @ID cluster-3-playout-loop
// @Accept json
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
// @Router /api/v3/cluster/process/{id}/playout/{inputid}/loop [put]
func (h *ClusterHandler) PlayoutLoop(c echo.Context) error {
	inputid := util.PathParam(c, "inputid")

	pid, nodeid, err := h.playoutNode(c, "write")
	if err != nil {
		return err
	}

	var command api.PlayoutLoopCommand

	if err := util.ShouldBindJSON(c, &command); err != nil {
		return apierrors.Err(http.StatusBadRequest, "", "invalid JSON: %s", err.Error())
	}

	switch command.Command {
	case "start":
	case "stop":
	default:
		return apierrors.Err(http.StatusBadRequest, "", "unknown command provided: known commands are: start, stop")
	}

	if err := h.proxy.PlayoutLoop(nodeid, pid, inputid, command); err != nil {
		return playoutError(err)
	}

	return c.NoContent(http.StatusNoContent)
}
