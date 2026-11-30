package api

import "net/http"

func (a *Server) directorySocket(w http.ResponseWriter, r *http.Request) error {
	d, token, err := a.device(r, "mobile", false)
	if err != nil {
		return err
	}
	a.Hub.ServeDirectory(w, r, d, token)
	return nil
}
