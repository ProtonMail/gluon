package response

type itemClosed struct{}

func ItemClosed() *itemClosed {
	return &itemClosed{}
}

func (c *itemClosed) String() string {
	return "CLOSED"
}
