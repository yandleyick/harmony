package driveapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

// Get opens exactly count bytes starting at off. The caller owns the context
// and must close the result. Only an exact, uncompressed 206 is accepted.
func (c *Client) Get(ctx context.Context, id string, off, count int64) (io.ReadCloser, error) {
	if off < 0 || count <= 0 {
		return nil, errInvalid
	}
	size, _, err := c.Stat(ctx, id)
	if err != nil {
		return nil, err
	}
	if off > size || count > size-off {
		return nil, errInvalid
	}
	end := off + count - 1
	headers := map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", off, end)}
	want := fmt.Sprintf("bytes %d-%d/%d", off, end, size)
	var result *rangeBody
	err = retry(ctx, func() error {
		resp, err := c.send(ctx, "GET", apiURL+"/files/"+id+"?alt=media", nil, 0, headers)
		if err != nil {
			return err
		}
		encoding := resp.Header.Get("Content-Encoding")
		if resp.StatusCode != http.StatusPartialContent || resp.Uncompressed ||
			len(resp.Header.Values("Content-Encoding")) > 1 || (encoding != "" && encoding != "identity") ||
			len(resp.Header.Values("Content-Range")) != 1 || resp.Header.Get("Content-Range") != want ||
			(resp.ContentLength != -1 && resp.ContentLength != count) {
			resp.Body.Close()
			return errResponse
		}
		result = &rangeBody{ctx: ctx, body: resp.Body, left: count}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type rangeBody struct {
	ctx  context.Context
	body io.ReadCloser
	left int64
	err  error
}

func (r *rangeBody) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	if r.left == 0 {
		// A chunked response can lie about the size in Content-Range.
		var extra [1]byte
		n, err := r.body.Read(extra[:])
		switch {
		case n != 0:
			r.err = errResponse
		case err == io.EOF:
			r.err = io.EOF
		case err != nil:
			r.err = interrupted(r.ctx)
		}
		return 0, r.err
	}
	n, err := r.body.Read(p[:min(int64(len(p)), r.left)])
	r.left -= int64(n)
	if err != nil {
		switch {
		case r.ctx.Err() != nil:
			r.err = r.ctx.Err()
		case err == io.EOF && r.left == 0:
			r.err = io.EOF
		default:
			r.err = io.ErrUnexpectedEOF
		}
	}
	return n, r.err
}
func (r *rangeBody) Close() error {
	if r.body.Close() != nil {
		return interrupted(r.ctx)
	}
	return nil
}
