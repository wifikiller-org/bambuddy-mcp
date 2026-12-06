package analysis

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"

	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

func checkModelSize(f *zip.File, total *uint64) error {
	if f.UncompressedSize64 > uint64(limits.Model.Value()) {
		return limits.Model.Error(f.Name, f.UncompressedSize64)
	}
	*total += f.UncompressedSize64
	if *total > uint64(limits.ModelTotal.Value()) {
		return limits.ModelTotal.Error("model XML through "+f.Name, *total)
	}
	return nil
}

func scanModel(f *zip.File, scan func(*xml.Decoder) error) error {
	return scanModelContext(context.Background(), f, scan)
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func scanModelContext(ctx context.Context, f *zip.File, scan func(*xml.Decoder) error) error {
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	defer r.Close()
	bounded := &io.LimitedReader{R: contextReader{ctx, r}, N: limits.Model.Value() + 1}
	d := xml.NewDecoder(bounded)
	if err = scan(d); err == nil {
		for {
			token, nextErr := d.Token()
			if nextErr == io.EOF {
				break
			}
			if nextErr != nil {
				err = nextErr
				break
			}
			switch value := token.(type) {
			case xml.CharData:
				if len(value) == 0 {
					continue
				}
				for _, c := range value {
					if c != ' ' && c != '\n' && c != '\r' && c != '\t' {
						err = fmt.Errorf("unexpected trailing XML text")
						break
					}
				}
			case xml.Comment:
			default:
				err = fmt.Errorf("unexpected trailing XML token %T", token)
			}
			if err != nil {
				break
			}
		}
	}
	if bounded.N == 0 {
		return limits.Model.Error(f.Name, uint64(limits.Model.Value()+1))
	}
	if err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	return nil
}

func decodeModel(f *zip.File, result any) error {
	return scanModel(f, func(d *xml.Decoder) error { return d.Decode(result) })
}
