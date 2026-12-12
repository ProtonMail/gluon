package imap

import (
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/ProtonMail/gluon/pkg/utils"
)

type parListWriter interface {
	writeString(string)
	writeByte(byte)
}

type singleParListWriter struct {
	b *strings.Builder
}

func (s *singleParListWriter) writeString(v string) {
	s.b.WriteString(v)
}

func (s *singleParListWriter) writeByte(v byte) {
	s.b.WriteByte(v)
}

type dualParListWriter struct {
	b1 *strings.Builder
	b2 *strings.Builder
}

func (d *dualParListWriter) writeString(v string) {
	d.b1.WriteString(v)
	d.b2.WriteString(v)
}

func (d *dualParListWriter) writeByte(v byte) {
	d.b1.WriteByte(v)
	d.b2.WriteByte(v)
}

// nolint: unused
func (d *dualParListWriter) toSingleWriterFrom1st() parListWriter {
	return &singleParListWriter{b: d.b1}
}

func (d *dualParListWriter) toSingleWriterFrom2nd() parListWriter {
	return &singleParListWriter{b: d.b2}
}

type paramList struct {
	firstItem bool
}

func newParamListWithGroup(writer parListWriter) paramList {
	writer.writeByte('(')

	return paramList{
		firstItem: true,
	}
}

func newParamListWithoutGroup() paramList {
	return paramList{
		firstItem: true,
	}
}

func (c *paramList) newChildList(writer parListWriter) paramList {
	c.firstItem = false
	return newParamListWithGroup(writer)
}

func (c *paramList) finish(writer parListWriter) {
	writer.writeByte(')')
}

func (c *paramList) onWrite(writer parListWriter) {
	if !c.firstItem {
		writer.writeByte(' ')
	}

	c.firstItem = false
}

func (c *paramList) addString(writer parListWriter, v string) *paramList {
	c.onWrite(writer)

	// A literal cannot carry NUL (RFC 3501 CHAR8 is %x01-FF).
	v = strings.ReplaceAll(v, "\x00", "")

	var str string

	// Value is empty -> NIL.
	// Any byte between 0x20 (space) and at/above 0x7F(delete) -> '{n}\r\n<bytes>'.
	// Else (~printable ASCII) use strconv.Quote.
	switch {
	case len(v) == 0:
		str = "NIL"
	case needsLiteral(v):
		str = "{" + strconv.Itoa(len(v)) + "}\r\n" + v
	default:
		str = strconv.Quote(v)
	}

	writer.writeString(str)

	return c
}

// needsLiteral checks whether a string holds a byte that is not in the given range from 0x20 or at/above 0x7F.
func needsLiteral(v string) bool {
	for i := 0; i < len(v); i++ {
		if b := v[i]; b < 0x20 || b >= 0x7F {
			return true
		}
	}

	return false
}

func (c *paramList) addNumber(writer parListWriter, v int) *paramList {
	c.onWrite(writer)

	str := strconv.Itoa(v)

	writer.writeString(str)

	return c
}

func (c *paramList) addMap(writer parListWriter, v map[string]string) *paramList {
	// RFC 3501 section 9: body-fld-param is NIL or at least one pair.
	if len(v) == 0 {
		return c.addString(writer, "")
	}

	c.onWrite(writer)

	keys := utils.Keys(v)

	slices.Sort(keys)

	child := c.newChildList(writer)

	for _, key := range keys {
		child.addString(writer, key).addString(writer, v[key])
	}

	child.finish(writer)

	return c
}

func (c *paramList) addAddresses(writer parListWriter, v []*mail.Address) *paramList {
	if len(v) == 0 {
		return c.addString(writer, "")
	}

	c.onWrite(writer)

	child := c.newChildList(writer)

	for _, addr := range v {
		var user, domain string

		if split := strings.Split(addr.Address, "@"); len(split) == 2 {
			user, domain = split[0], split[1]
		}

		fields := child.newChildList(writer)

		fields.
			addString(writer, addr.Name).
			addString(writer, "").
			addString(writer, user).
			addString(writer, domain)

		fields.finish(writer)
	}

	child.finish(writer)

	return c
}
