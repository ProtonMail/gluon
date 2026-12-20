package response

type enabled struct {
	caps []string
}

func Enabled(caps ...string) *enabled {
	return &enabled{caps: caps}
}

func (r *enabled) Send(s Session) error {
	return s.WriteResponse(r.String())
}

func (r *enabled) String() string {
	if len(r.caps) == 0 {
		return "* ENABLED"
	}

	return "* ENABLED " + join(r.caps)
}
