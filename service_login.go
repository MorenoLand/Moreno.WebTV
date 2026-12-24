package main

import (
	"bytes"
	"crypto/des"
	"crypto/md5"
	"crypto/rand"
	"crypto/rc4"
	"encoding/base64"
	"encoding/binary"
	"sync"
)

const (
	serviceChallengeSize = 96
	serviceEchoSize      = 40
)

type serviceLogin struct {
	mu          sync.Mutex
	id          []byte
	echo        []byte
	requestKey  []byte
	replyKey    []byte
	responseKey []byte
}

func serviceDES(key, data []byte, decrypt bool) []byte {
	block, err := des.NewCipher(key)
	if err != nil {
		panic(err)
	}
	result, apply := make([]byte, len(data)), block.Encrypt
	if decrypt {
		apply = block.Decrypt
	}
	for i := 0; i < len(data); i += des.BlockSize {
		apply(result[i:], data[i:])
	}
	return result
}

func serviceTicket() string {
	ticket := make([]byte, 24)
	rand.Read(ticket)
	return base64.StdEncoding.EncodeToString(ticket)
}

func (l *serviceLogin) challenge() (initialKey, challenge string) {
	secret := make([]byte, 2*des.BlockSize+serviceChallengeSize)
	rand.Read(secret)
	key, id, plain := secret[:8], secret[8:16], secret[16:]
	sum := md5.Sum(plain[:80])
	copy(plain[80:], sum[:])
	l.mu.Lock()
	l.id, l.echo, l.requestKey, l.replyKey, l.responseKey = id, plain[:40], plain[40:56], plain[56:72], plain[72:80]
	l.mu.Unlock()
	padded := append(bytes.Clone(plain), bytes.Repeat([]byte{des.BlockSize}, des.BlockSize)...)
	return base64.StdEncoding.EncodeToString(key), base64.StdEncoding.EncodeToString(append(bytes.Clone(id), serviceDES(key, padded, false)...))
}

func (l *serviceLogin) accepts(response string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	data, err := base64.StdEncoding.DecodeString(response)
	if err != nil || l.id == nil || len(data) != 2*des.BlockSize+md5.Size+serviceEchoSize || !bytes.Equal(data[:des.BlockSize], l.id) {
		return false
	}
	sum := md5.Sum(l.echo)
	want := append(append(sum[:], l.echo...), bytes.Repeat([]byte{des.BlockSize}, des.BlockSize)...)
	return bytes.Equal(serviceDES(l.responseKey, data[des.BlockSize:], true), want)
}

func (l *serviceLogin) streams(incarnation uint32) (requests, replies *rc4.Cipher, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.id == nil {
		return nil, nil, false
	}
	stream := func(key []byte) *rc4.Cipher {
		sum := md5.Sum(append(binary.BigEndian.AppendUint32(bytes.Clone(key), incarnation), key...))
		cipher, _ := rc4.NewCipher(sum[:])
		return cipher
	}
	return stream(l.requestKey), stream(l.replyKey), true
}
