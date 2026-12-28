// The companion runs beside Uptime. It reads the game's local API and reports to the alert
// service. It never changes the game and accepts no connections.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const appName = "uptime-companion"

// Set when building: -ldflags "-X main.version=1.2.3"
var version = "dev"

func main() {
	defaultService := "https://uptime.nuxx.lol"
	if s := os.Getenv("COMPANION_SERVICE"); s != "" {
		defaultService = s
	}
	serviceURL := flag.String("service", defaultService, "address of the alert service")
	gameURL := flag.String("game", "http://127.0.0.1:9875", "address of the game's local API")
	unpair := flag.Bool("unpair", false, "forget this computer's pairing and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(appName, version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := run(ctx, *serviceURL, *gameURL, *unpair); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func say(format string, args ...any) {
	fmt.Printf(time.Now().Format("15:04:05")+"  "+format+"\n", args...)
}

func run(ctx context.Context, serviceURL, gameURL string, unpair bool) error {
	service, err := newService(serviceURL)
	if err != nil {
		return err
	}
	store, err := newTokenStore(service.base)
	if err != nil {
		return err
	}
	if unpair {
		if err := store.Clear(); err != nil {
			return err
		}
		fmt.Println("This computer has forgotten its pairing. Remove it on the website too, or you will get a lost-contact alert.")
		return nil
	}
	game := newGame(gameURL)
	for {
		token, err := store.Load()
		if err != nil {
			return fmt.Errorf("can't read the saved pairing: %w", err)
		}
		if token == "" {
			if token, err = pair(ctx, service); err != nil {
				return err
			}
			if err := store.Save(token); err != nil {
				return fmt.Errorf("can't save the pairing: %w", err)
			}
		}
		say("Connected to %s. Press Ctrl+C to stop.", service.base)
		err = watch(ctx, game, service, token, say)
		if !errors.Is(err, errUnpaired) {
			return err
		}
		say("This computer was removed on the website.")
		if err := store.Clear(); err != nil {
			return err
		}
	}
}

// pair shows a code and waits until a signed-in player enters it. Expired codes are replaced.
func pair(ctx context.Context, service *Service) (string, error) {
	name, _ := os.Hostname()
	request := PairStartRequest{strings.TrimSuffix(name, ".local"), platform(), version}
	for {
		start, err := service.StartPairing(ctx, request)
		if err != nil {
			return "", err
		}
		fmt.Printf("\nTo connect this computer, open  %s\nand enter the code              %s\n\n", clean(start.VerifyURL), clean(start.Code))
		say("Waiting for the code to be entered. It works for %d minutes.", start.ExpiresInS/60)
		interval := time.Duration(max(start.PollIntervalS, 1)) * time.Second
		// A little past the end, so the service is the one to say it has expired.
		deadline := time.Now().Add(time.Duration(start.ExpiresInS)*time.Second + time.Minute)
		for expired := false; !expired; {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(interval):
			}
			// A failed request is only a hiccup; the code is still good.
			answer, err := service.PollPairing(ctx, start.PollToken)
			switch {
			case err == nil && answer.Status == "paired" && answer.Token != "":
				say("Paired.")
				return answer.Token, nil
			case err == nil && answer.Status == "expired", time.Now().After(deadline):
				expired = true
			}
		}
		say("That code has expired. Here is a new one.")
	}
}

func platform() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows", "linux":
		return runtime.GOOS
	default:
		return "other"
	}
}

func newRunID() string { return rand.Text() }

// clean drops control characters from text that came from elsewhere before it is printed.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
