package main

import (
	"bufio"
	"crypto/cipher"
	"crypto/rc4"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

const (
	servicePort       = 1615
	serviceFlags      = 4
	serviceMaxBody    = 1 << 20
	serviceHangupWait = 2 * modemSecondCycles
	serviceIdleLimit  = 600
	serviceHome       = "wtv-home:/home"
	serviceLoginURL   = "wtv-head-waiter:/login"
	serviceTVHome     = "wtv-home:/tv"
	serviceSetup      = "/setup"
	serviceLoginPage  = `<html><head><title>Connecting</title><display switchtowebmode skipback nooptions><meta http-equiv="refresh" content="0; url=wtv-head-waiter:` + serviceSetup + `"></head><body bgcolor="#191919" text="#cbcbcb"><p>Connecting</p></body></html>`
	serviceHomePage   = `<html><head><title>Home</title><display switchtowebmode noscroll></head><body bgcolor="#191919" text="#cbcbcb" link="#ffdd33" vlink="#ffdd33" hspace="30" vspace="60"><table cellspacing="0" cellpadding="0" width="500"><tr><td width="150" height="56"><a href="` + serviceTVHome + `"><font size="5"><b>TV Home</b></font></a><td><font color="#989898">Watch TV and change channels</font><tr><td width="150" height="56"><a href="file://disk/Browser/Games/Games.html"><font size="5"><b>Games</b></font></a><td><font color="#989898">Play the games stored on the disk</font><tr><td width="150" height="56"><a href="file://disk/Music/index.html"><font size="5"><b>Music</b></font></a><td><font color="#989898">Listen to the music stored on the disk</font><tr><td width="150" height="56"><a href="file://disk/browser/DiskFlash/tvhtmls/setup.html"><font size="5"><b>Settings</b></font></a><td><font color="#989898">Change TV, picture and dialing settings</font></table></body></html>`
)

type serviceRequest struct {
	method  string
	url     string
	web     bool
	headers map[string]string
}

func readServiceRequest(reader *bufio.Reader) (serviceRequest, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return serviceRequest{}, err
	}
	method, url, found := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
	if !found {
		return serviceRequest{}, errors.New("malformed request")
	}
	request, length := serviceRequest{method: method, headers: map[string]string{}}, int64(0)
	if target, version, versioned := strings.Cut(url, " "); versioned {
		url, request.web = target, strings.HasPrefix(version, "HTTP/")
	}
	request.url = url
	for {
		line, err = reader.ReadString('\n')
		if err != nil {
			return serviceRequest{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, _ := strings.Cut(line, ":")
		request.headers[strings.ToLower(name)] = strings.TrimSpace(value)
		if strings.EqualFold(name, "Content-Length") {
			if length, err = strconv.ParseInt(strings.TrimSpace(value), 10, 32); err != nil || length < 0 || length > serviceMaxBody {
				return serviceRequest{}, errors.New("invalid content length")
			}
		}
	}
	_, err = io.CopyN(io.Discard, reader, length)
	return request, err
}

func serviceReply(status string, headers []string, contentType, body string) string {
	var reply strings.Builder
	fmt.Fprintf(&reply, "%s\r\n", status)
	for _, header := range headers {
		fmt.Fprintf(&reply, "%s\r\n", header)
	}
	fmt.Fprintf(&reply, "Content-Type: %s\r\nContent-Length: %d\r\n\r\n%s", contentType, len(body), body)
	return reply.String()
}

func (l *serviceLogin) answer(request serviceRequest) (reply string, redial bool) {
	host := netip.AddrFrom4(pppPeerAddress)
	path, _, _ := strings.Cut(request.url, "?")
	if request.web && path == "/relogin" {
		return serviceReply("HTTP/1.0 200 OK", nil, "text/html", serviceLoginPage), false
	}
	if request.web && path != serviceSetup {
		return serviceReply("HTTP/1.0 404 Not Found", nil, "text/html", ""), false
	}
	if request.web {
		setup := fmt.Sprintf("client:ConfirmConnectSetup?machine=%s&port=%d&ServiceType=custom&useDirectConnection=true&useEncryption=true&Connect=Connect", host, servicePort)
		return serviceReply("HTTP/1.0 302 Found", []string{"Location: " + setup}, "text/html", ""), true
	}
	switch path {
	case "wtv-1800:/preregister":
		headers := []string{"wtv-service: reset"}
		for i, name := range []string{"wtv-1800", "wtv-head-waiter", "wtv-home", "wtv-setup", "wtv-cookie", "wtv-*"} {
			headers = append(headers, fmt.Sprintf("wtv-service: name=%s host=%s port=%d flags=0x%08x connections=1", name, host, servicePort+i, serviceFlags))
		}
		headers = append(headers, fmt.Sprintf("wtv-input-timeout: %d", serviceIdleLimit), fmt.Sprintf("wtv-tvconnection-timeout: %d", serviceIdleLimit))
		key, challenge := l.challenge()
		return serviceReply("200 OK", append(headers, "wtv-initial-key: "+key, "wtv-challenge: "+challenge, "wtv-home-url: "+serviceHome, "wtv-visit: "+serviceLoginURL), "text/html", ""), false
	case serviceLoginURL:
		if !l.accepts(request.headers["wtv-challenge-response"]) {
			return serviceReply("400 Sign-on was not accepted", nil, "text/html", ""), false
		}
		return serviceReply("200 OK", []string{"wtv-ticket: " + serviceTicket(), "wtv-visit: " + serviceHome}, "text/html", ""), false
	case "wtv-setup:/get", "wtv-cookie:/list":
		return serviceReply("200 OK", nil, "text/plain", ""), false
	case serviceTVHome:
		return serviceReply("302 Found", []string{"Location: client:gototvhome"}, "text/html", ""), false
	case serviceHome:
		return serviceReply("200 OK", nil, "text/html", serviceHomePage), false
	}
	return serviceReply("404 Not found", nil, "text/html", ""), false
}

func (l *serviceLogin) run(connection net.Conn, redial func()) {
	defer connection.Close()
	reader := bufio.NewReader(connection)
	var replies *rc4.Cipher
	for {
		request, err := readServiceRequest(reader)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				fmt.Printf("service: %v\n", err)
			}
			return
		}
		if request.method == "SECURE" && request.headers["wtv-encryption"] != "true" {
			continue
		}
		if request.method == "SECURE" && replies == nil {
			incarnation, err := strconv.ParseUint(request.headers["wtv-incarnation"], 10, 32)
			requests, stream, ok := l.streams(uint32(incarnation))
			if err != nil || !ok {
				fmt.Println("service: secure connection without a session")
				return
			}
			reader, replies = bufio.NewReader(&cipher.StreamReader{S: requests, R: reader}), stream
			continue
		}
		reply, hangup := l.answer(request)
		status, _, _ := strings.Cut(reply, "\r\n")
		fmt.Printf("service %s %s: %s secure=%t\n", request.method, request.url, status, replies != nil)
		if head, body, _ := strings.Cut(reply, "\r\n\r\n"); replies != nil && body != "" {
			sealed := []byte(body)
			replies.XORKeyStream(sealed, sealed)
			reply = head + "\r\nwtv-encrypted: true\r\n\r\n" + string(sealed)
		}
		if _, err := io.WriteString(connection, reply); err != nil {
			return
		}
		if hangup {
			redial()
		}
		if request.web {
			return
		}
	}
}
