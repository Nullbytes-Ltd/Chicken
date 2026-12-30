// Command identity provisions one local FXC pair. Never send a private key
// through the guest serial port or persist a CA signing key.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"
)

func write(name, tag string, data []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = pem.Encode(f, &pem.Block{Type: tag, Bytes: data})
	return errors.Join(err, f.Close())
}

func key(name string) (ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	data, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return pub, write(name, "PRIVATE KEY", data)
}

func issue(pub string, guestTime, now time.Time) error {
	address, err := netip.ParseAddr(os.Getenv("CHICKEN_FXC_WORKER_IPV4"))
	if err != nil || !address.Is4() || !address.IsPrivate() {
		return errors.New("expected the enrolled worker's private IPv4 address")
	}
	b, err := hex.DecodeString(pub)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return errors.New("invalid guest public key")
	}
	root, secret, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	server, err := key("worker.key")
	if err != nil {
		return err
	}
	// A saved, offline VM can have a different clock. Each leaf is valid
	// for 35 minutes on its verifier. Do not change clocks or skip validation.
	cert := func(n int64, name string, clock time.Time) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(n), Subject: pkix.Name{CommonName: name}, NotBefore: clock.Add(-5 * time.Minute), NotAfter: clock.Add(30 * time.Minute), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
	}
	ca := cert(1, "Chicken ephemeral FXC test", now)
	ca.IsCA = true
	ca.MaxPathLenZero = true
	ca.KeyUsage = x509.KeyUsageCertSign
	worker := cert(2, "Chicken worker", guestTime)
	worker.IPAddresses = []net.IP{address.AsSlice()}
	worker.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	guest := cert(3, "Chicken initiator", now)
	guest.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	if ca.NotBefore.After(worker.NotBefore) {
		ca.NotBefore = worker.NotBefore
	}
	if ca.NotAfter.Before(worker.NotAfter) {
		ca.NotAfter = worker.NotAfter
	}
	for _, item := range []struct {
		name string
		cert *x509.Certificate
		key  ed25519.PublicKey
	}{
		{"ca.pem", ca, root}, {"worker.pem", worker, server}, {"initiator.pem", guest, ed25519.PublicKey(b)},
	} {
		der, err := x509.CreateCertificate(rand.Reader, item.cert, ca, item.key, secret)
		if err != nil {
			return err
		}
		if err = write(item.name, "CERTIFICATE", der); err != nil {
			return err
		}
	}
	return nil
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "settle" {
		return waitIdle(afterLink)
	}
	if len(args) == 1 && args[0] == "idle" {
		return waitIdle(beforeRun)
	}
	if len(args) == 1 && args[0] == "guest" {
		pub, err := key("initiator.key")
		if err == nil {
			fmt.Printf("%x\n", pub)
		}
		return err
	}
	if len(args) == 3 && args[0] == "worker" {
		t, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil || t < 1577836800 || t > 4102444800 {
			return errors.New("invalid guest time")
		}
		return issue(args[1], time.Unix(t, 0), time.Now())
	}
	return errors.New("expected settle, idle, guest or worker GUEST_PUBLIC_HEX GUEST_UNIX_SECONDS")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
