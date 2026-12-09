package camera

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RTSP servers can redirect clients or advertise arbitrary SDP control URLs.
// The single-connection relay rejects redirects and foreign control origins,
// and rewrites same-origin controls to loopback before FFmpeg can see them.
type rtspRelay struct {
	ctx      context.Context
	listener net.Listener
	remote   *url.URL
	local    *url.URL
	dial     func(context.Context, string, string) (net.Conn, error)
	cancel   context.CancelFunc
	done     chan struct{}
}

func newRTSPRelay(ctx context.Context, raw string) (*rtspRelay, error) {
	remote, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid registered RTSP address")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cannot create bounded camera relay")
	}
	local := *remote
	local.Host = listener.Addr().String()
	ctx, cancel := context.WithCancel(ctx)
	r := &rtspRelay{ctx: ctx, listener: listener, remote: remote, local: &local, dial: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, cancel: cancel, done: make(chan struct{})}
	return r, nil
}

func (r *rtspRelay) close() {
	r.cancel()
	r.listener.Close()
	<-r.done
}

func (r *rtspRelay) run() {
	ctx := r.ctx
	defer close(r.done)
	stop := context.AfterFunc(ctx, func() { r.listener.Close() })
	defer stop()
	local, err := r.listener.Accept()
	r.listener.Close()
	if err != nil {
		return
	}
	defer local.Close()
	host := r.remote.Host
	if r.remote.Port() == "" {
		host = net.JoinHostPort(r.remote.Hostname(), "554")
	}
	remote, err := r.dial(ctx, "tcp", host)
	if err != nil {
		return
	}
	defer remote.Close()
	deadline := time.Now().Add(Timeout)
	local.SetDeadline(deadline)
	remote.SetDeadline(deadline)
	stopConnections := context.AfterFunc(ctx, func() { local.Close(); remote.Close() })
	defer stopConnections()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		relayMessages(remote, local, r.local, r.remote, true)
		local.Close()
		remote.Close()
	}()
	relayMessages(local, remote, r.remote, r.local, false)
	local.Close()
	remote.Close()
	wg.Wait()
}

func controlURL(raw string, from, to *url.URL) (string, error) {
	if strings.ContainsAny(raw, "\\\r\n") || strings.HasPrefix(raw, "//") {
		return "", fmt.Errorf("invalid RTSP control")
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" {
		return "", fmt.Errorf("invalid RTSP control")
	}
	if u.IsAbs() {
		host, hostErr := netip.ParseAddr(u.Hostname())
		allowed, allowedErr := netip.ParseAddr(from.Hostname())
		if u.Scheme != "rtsp" || hostErr != nil || allowedErr != nil || host != allowed || rtspPort(u) != rtspPort(from) {
			return "", fmt.Errorf("foreign RTSP control")
		}
		u.Host = to.Host
		return u.String(), nil
	}
	if u.Host != "" || strings.Contains(raw, ":") {
		return "", fmt.Errorf("foreign RTSP control")
	}
	return raw, nil
}

func rtspPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	return "554"
}

func relayMessages(dst io.Writer, src io.Reader, from, to *url.URL, request bool) error {
	reader := bufio.NewReaderSize(io.LimitReader(src, 32<<20), 8192)
	for {
		first, err := reader.Peek(1)
		if err != nil {
			return err
		}
		if first[0] == '$' {
			header := make([]byte, 4)
			if _, err := io.ReadFull(reader, header); err != nil {
				return err
			}
			if _, err := dst.Write(header); err != nil {
				return err
			}
			if _, err := io.CopyN(dst, reader, int64(binary.BigEndian.Uint16(header[2:]))); err != nil {
				return err
			}
			continue
		}
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return err
		}
		start := strings.TrimSpace(string(line))
		fields := strings.Fields(start)
		if len(fields) < 3 || (request && len(fields) != 3) {
			return fmt.Errorf("invalid RTSP start line")
		}
		if request {
			switch fields[0] {
			case "OPTIONS", "DESCRIBE", "SETUP", "PLAY", "TEARDOWN", "GET_PARAMETER":
			default:
				return fmt.Errorf("non-read-only RTSP method refused")
			}
			if fields[1] != "*" {
				fields[1], err = controlURL(fields[1], from, to)
				if err != nil {
					return err
				}
			}
			start = strings.Join(fields, " ")
		} else if fields[0] != "RTSP/1.0" || strings.HasPrefix(fields[1], "3") {
			return fmt.Errorf("RTSP redirect or invalid response refused")
		}
		headers, bodySize, total := []string{}, 0, len(start)
		for {
			line, err = reader.ReadSlice('\n')
			if err != nil {
				return err
			}
			total += len(line)
			if total > 64<<10 {
				return fmt.Errorf("RTSP headers exceed limit")
			}
			h := strings.TrimRight(string(line), "\r\n")
			if h == "" {
				break
			}
			key, value, ok := strings.Cut(h, ":")
			if !ok || key != strings.TrimSpace(key) || strings.ContainsAny(h, "\r\n\x00") {
				return fmt.Errorf("invalid RTSP header")
			}
			value = strings.TrimSpace(value)
			switch strings.ToLower(key) {
			case "location":
				return fmt.Errorf("RTSP redirects refused")
			case "content-base", "content-location":
				value, err = controlURL(value, from, to)
				if err != nil {
					return err
				}
			case "content-length":
				bodySize, err = strconv.Atoi(value)
				if err != nil || bodySize < 0 || bodySize > 1<<20 {
					return fmt.Errorf("RTSP body exceeds limit")
				}
				continue
			}
			headers = append(headers, key+": "+value)
		}
		body := make([]byte, bodySize)
		if _, err := io.ReadFull(reader, body); err != nil {
			return err
		}
		if !request && bodySize > 0 {
			lines := strings.Split(string(body), "\n")
			for i, line := range lines {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(strings.ToLower(trimmed), "a=control:") {
					value, err := controlURL(strings.TrimSpace(trimmed[len("a=control:"):]), from, to)
					if err != nil {
						return err
					}
					lines[i] = "a=control:" + value + "\r"
				}
			}
			body = []byte(strings.Join(lines, "\n"))
		}
		headers = append(headers, "Content-Length: "+strconv.Itoa(len(body)))
		if _, err := fmt.Fprintf(dst, "%s\r\n%s\r\n\r\n", start, strings.Join(headers, "\r\n")); err != nil {
			return err
		}
		if _, err := dst.Write(body); err != nil {
			return err
		}
	}
}
