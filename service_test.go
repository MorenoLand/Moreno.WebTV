package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func serviceExchange(t *testing.T, connection net.Conn, reader *bufio.Reader, request string) (string, map[string][]string, string) {
	t.Helper()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(connection, request); err != nil {
		t.Fatal(err)
	}
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	headers, length := map[string][]string{}, 0
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
		name, value, _ := strings.Cut(strings.TrimRight(line, "\r\n"), ": ")
		headers[name] = append(headers[name], value)
	}
	fmt.Sscan(headers["Content-Length"][0], &length)
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(status, "\r\n"), headers, string(body)
}

func TestServiceRedirectsWebLoginToConnectSetupAndRedials(t *testing.T) {
	bus, redialed := NewBus(), make(chan struct{}, 1)
	request := func(path string) (*http.Response, string) {
		connection, err := bus.dialService(netip.MustParseAddrPort("192.0.2.1:1601"), func() { redialed <- struct{}{} })
		if err != nil {
			t.Fatal(err)
		}
		defer connection.Close()
		connection.SetDeadline(time.Now().Add(5 * time.Second))
		go io.WriteString(connection, "GET "+path+" HTTP/1.0\r\nAccept-Language: en\r\n\r\n")
		response, err := http.ReadResponse(bufio.NewReader(connection), nil)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response, string(body)
	}
	response, page := request("/relogin?relogin=true")
	_, next, _ := strings.Cut(page, "url=wtv-head-waiter:")
	next, _, _ = strings.Cut(next, "\"")
	if response.StatusCode != http.StatusOK || !strings.Contains(page, "<display switchtowebmode") || next != "/setup" {
		t.Fatalf("login page %d %q", response.StatusCode, page)
	}
	if len(redialed) != 0 {
		t.Fatal("call was ended before the client asked for its setup")
	}
	response, _ = request(next)
	setup, err := url.Parse(response.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	query := setup.Query()
	if response.StatusCode != http.StatusFound || setup.Scheme != "client" || query.Get("machine") != "10.0.2.2" || query.Get("port") != "1615" || query.Get("ServiceType") != "custom" {
		t.Fatalf("redirect %d %s", response.StatusCode, setup)
	}
	select {
	case <-redialed:
	case <-time.After(5 * time.Second):
		t.Fatal("call was not ended after the redirect")
	}
}

func TestServiceKeepsConnectionThroughLogin(t *testing.T) {
	connection, service := net.Pipe()
	defer connection.Close()
	go new(serviceLogin).run(service, func() { t.Error("login ended the call") })
	reader := bufio.NewReader(connection)
	status, headers, _ := serviceExchange(t, connection, reader, "GET wtv-1800:/preregister\r\nwtv-request-type: primary\r\n\r\n")
	if status != "200 OK" || headers["wtv-visit"][0] != serviceLoginURL || headers["wtv-service"][0] != "reset" {
		t.Fatalf("registration %q %v", status, headers)
	}
	for _, name := range []string{"wtv-input-timeout", "wtv-tvconnection-timeout"} {
		if value := headers[name]; len(value) != 1 || value[0] != "600" {
			t.Fatalf("%s = %q", name, value)
		}
	}
	services := strings.Join(headers["wtv-service"], "\n")
	for i, name := range []string{"wtv-1800", "wtv-head-waiter", "wtv-home", "wtv-setup", "wtv-cookie", "wtv-*"} {
		if !strings.Contains(services, fmt.Sprintf("name=%s host=10.0.2.2 port=%d flags=0x00000004", name, servicePort+i)) {
			t.Fatalf("%s is not announced in %q", name, services)
		}
	}
	if status, _, body := serviceExchange(t, connection, reader, "GET wtv-cookie:/list\r\n\r\n"); status != "200 OK" || body != "" {
		t.Fatalf("cookies %q %q", status, body)
	}
	if status, _, _ := serviceExchange(t, connection, reader, "POST wtv-home:/missing\r\nContent-Length: 5\r\n\r\nhello"); status != "404 Not found" {
		t.Fatalf("unknown page %q", status)
	}
	if status, headers, body := serviceExchange(t, connection, reader, "GET wtv-home:/home?a=1\r\n\r\n"); status != "200 OK" || headers["Content-Type"][0] != "text/html" || body != serviceHomePage {
		t.Fatalf("home %q %v %q", status, headers, body)
	}
	if links := strings.Count(serviceHomePage, "<a href="); links != 4 || strings.Count(serviceHomePage, `href="file://disk/`) != 3 || !strings.Contains(serviceHomePage, `href="`+serviceTVHome+`"`) {
		t.Fatalf("home has %d links", links)
	}
	if strings.Contains(serviceHomePage, `href="client:`) {
		t.Fatal("home links straight to a client address, which the client refuses on an unencrypted page")
	}
	if status, headers, _ := serviceExchange(t, connection, reader, "GET "+serviceTVHome+"\r\n\r\n"); status != "302 Found" || headers["Location"][0] != "client:gototvhome" {
		t.Fatalf("TV home %q %v", status, headers)
	}
}

func TestServiceRejectsOversizedBody(t *testing.T) {
	connection, service := net.Pipe()
	defer connection.Close()
	go new(serviceLogin).run(service, func() {})
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	go io.WriteString(connection, "POST wtv-home:/home\r\nContent-Length: 99999999\r\n\r\n")
	if reply, err := io.ReadAll(connection); err != nil || len(reply) != 0 {
		t.Fatalf("reply %q, %v", reply, err)
	}
}

func TestPPPPeerEndsCallAfterRedialRequest(t *testing.T) {
	peer, now := newPPPPeer(), uint64(0)
	peer.now = func() uint64 { return now }
	if peer.closed() {
		t.Fatal("call ended before a redial request")
	}
	peer.redial.Store(true)
	if peer.closed() {
		t.Fatal("call ended before the hangup wait")
	}
	if now += serviceHangupWait; !peer.closed() {
		t.Fatal("call still open after the hangup wait")
	}
}

func TestPPPPeerWaitsLongerForSlowGuest(t *testing.T) {
	const login = 25 * modemSecondCycles
	peer, now := newPPPPeer(), uint64(login)
	peer.now = func() uint64 { return now }
	peer.dialed.Store(true)
	peer.closed()
	now += 40 * modemSecondCycles
	peer.dialed.Store(true)
	peer.redial.Store(true)
	peer.closed()
	if now += login - 1; peer.closed() {
		t.Fatal("call ended before the guest's login time passed again")
	}
	if now++; !peer.closed() {
		t.Fatal("call still open after the guest's login time")
	}
}

func TestServiceKeepsCallOpenForOtherWebRequests(t *testing.T) {
	reply, redial := new(serviceLogin).answer(serviceRequest{method: "GET", url: "/index.html", web: true})
	if redial || !strings.HasPrefix(reply, "HTTP/1.0 404 ") {
		t.Fatalf("redial=%v reply=%q", redial, reply)
	}
}
