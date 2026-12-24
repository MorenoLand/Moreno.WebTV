package main

import (
	"bufio"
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
	serviceTVHome     = "wtv-home:/tv"
	serviceSetup      = "/setup"
	serviceLoginPage  = `<html><head><title>Connecting</title><display switchtowebmode skipback nooptions><meta http-equiv="refresh" content="0; url=wtv-head-waiter:` + serviceSetup + `"></head><body bgcolor="#191919" text="#cbcbcb"><p>Connecting</p></body></html>`
	serviceHomePage   = `<html><head><title>Home</title><display switchtowebmode></head><body bgcolor="#191919" text="#cbcbcb" link="#ffdd33" vlink="#ffdd33"><h1>Connected</h1><p>The built-in service answered this call.</p><p><a href="` + serviceTVHome + `">TV Home</a></p></body></html>`
)

type serviceRequest struct {
	method string
	url    string
	web    bool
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
	request, length := serviceRequest{method: method}, int64(0)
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
		if name, value, _ := strings.Cut(line, ":"); strings.EqualFold(name, "Content-Length") {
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

func answerService(request serviceRequest) (reply string, redial bool) {
	host := netip.AddrFrom4(pppPeerAddress)
	path, _, _ := strings.Cut(request.url, "?")
	if request.web && path == "/relogin" {
		return serviceReply("HTTP/1.0 200 OK", nil, "text/html", serviceLoginPage), false
	}
	if request.web && path != serviceSetup {
		return serviceReply("HTTP/1.0 404 Not Found", nil, "text/html", ""), false
	}
	if request.web {
		setup := fmt.Sprintf("client:ConfirmConnectSetup?machine=%s&port=%d&ServiceType=custom&useDirectConnection=true&Connect=Connect", host, servicePort)
		return serviceReply("HTTP/1.0 302 Found", []string{"Location: " + setup}, "text/html", ""), true
	}
	switch path {
	case "wtv-1800:/preregister":
		headers := []string{"wtv-service: reset"}
		for _, name := range []string{"wtv-1800", "wtv-head-waiter", "wtv-home", "wtv-setup", "wtv-cookie", "wtv-*"} {
			headers = append(headers, fmt.Sprintf("wtv-service: name=%s host=%s port=%d flags=0x%08x connections=1", name, host, servicePort, serviceFlags))
		}
		headers = append(headers, fmt.Sprintf("wtv-input-timeout: %d", serviceIdleLimit), fmt.Sprintf("wtv-tvconnection-timeout: %d", serviceIdleLimit))
		return serviceReply("200 OK", append(headers, "wtv-home-url: "+serviceHome, "wtv-visit: "+serviceHome), "text/html", ""), false
	case "wtv-setup:/get", "wtv-cookie:/list":
		return serviceReply("200 OK", nil, "text/plain", ""), false
	case serviceTVHome:
		return serviceReply("302 Found", []string{"Location: client:gototvhome"}, "text/html", ""), false
	case serviceHome:
		return serviceReply("200 OK", nil, "text/html", serviceHomePage), false
	}
	return serviceReply("404 Not found", nil, "text/html", ""), false
}

func runService(connection net.Conn, redial func()) {
	defer connection.Close()
	reader := bufio.NewReader(connection)
	for {
		request, err := readServiceRequest(reader)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				fmt.Printf("service: %v\n", err)
			}
			return
		}
		reply, hangup := answerService(request)
		status, _, _ := strings.Cut(reply, "\r\n")
		fmt.Printf("service %s %s: %s\n", request.method, request.url, status)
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
