package client

import (
	"io"
	"net/url"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/mem"
	"github.com/datarhei/core/v16/restream/app"
)

func playoutPath(id app.ProcessID, inputid, path string) (string, *url.Values) {
	query := &url.Values{}
	query.Set("domain", id.Domain)

	return "/v3/process/" + url.PathEscape(id.ID) + "/playout/" + url.PathEscape(inputid) + path, query
}

func (r *restclient) PlayoutStatus(id app.ProcessID, inputid string) (api.PlayoutStatus, error) {
	var status api.PlayoutStatus

	path, query := playoutPath(id, inputid, "/status")

	data, err := r.call("GET", path, query, nil, "", nil)
	if err != nil {
		return status, err
	}

	err = json.Unmarshal(data, &status)

	return status, err
}

func (r *restclient) PlayoutKeyframe(id app.ProcessID, inputid, name string) ([]byte, error) {
	path, query := playoutPath(id, inputid, "/keyframe/"+url.PathEscape(name))

	return r.call("GET", path, query, nil, "", nil)
}

func (r *restclient) PlayoutErrorframeEncode(id app.ProcessID, inputid string) error {
	path, query := playoutPath(id, inputid, "/errorframe/encode")

	_, err := r.call("GET", path, query, nil, "", nil)

	return err
}

func (r *restclient) PlayoutSetErrorframe(id app.ProcessID, inputid, name string, data io.Reader) error {
	path, query := playoutPath(id, inputid, "/errorframe/"+url.PathEscape(name))

	_, err := r.call("PUT", path, query, nil, "application/octet-stream", data)

	return err
}

func (r *restclient) PlayoutReopenInput(id app.ProcessID, inputid string) error {
	path, query := playoutPath(id, inputid, "/reopen")

	_, err := r.call("GET", path, query, nil, "", nil)

	return err
}

func (r *restclient) PlayoutLoop(id app.ProcessID, inputid string, command api.PlayoutLoopCommand) error {
	buf := mem.Get()
	defer mem.Put(buf)

	e := json.NewEncoder(buf)
	e.Encode(command)

	path, query := playoutPath(id, inputid, "/loop")

	_, err := r.call("PUT", path, query, nil, "application/json", buf.Reader())

	return err
}
