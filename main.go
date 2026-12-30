// The companion runs beside Uptime. It reads the game's local API and reports to the alert
// service. It never changes the game and accepts no connections.
//
// Where to find things:
//
//   - main.go starts the app and pairs this computer with a player's account.
//   - watch.go decides what to report and when. It holds the main loop.
//   - game.go and incidents.go read the game's local API.
//   - service.go sends messages to the alert service.
//   - token.go keeps the secret that identifies this computer.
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

// appName names the app in requests, in the keychain and in the settings directory.
const appName = "uptime-companion"

// version is set when building: -ldflags "-X main.version=1.2.3"
var version = "dev"

func main() {
	defaultServiceURL := "https://uptime.nuxx.lol"
	if serviceFromEnvironment := os.Getenv("COMPANION_SERVICE"); serviceFromEnvironment != "" {
		defaultServiceURL = serviceFromEnvironment
	}
	serviceURL := flag.String("service", defaultServiceURL, "address of the alert service")
	gameURL := flag.String("game", "http://127.0.0.1:9875", "address of the game's local API")
	unpair := flag.Bool("unpair", false, "forget this computer's pairing and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(appName, version)
		return
	}

	// ctx ends when the player presses Ctrl+C, closes the terminal or shuts the computer down.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	err := run(ctx, *serviceURL, *gameURL, *unpair)
	// Once ctx has ended, an error only means that something was interrupted by closing the app.
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// say prints a line for the player, with the time in front.
func say(format string, args ...any) {
	fmt.Printf(time.Now().Format("15:04:05")+"  "+format+"\n", args...)
}

// run pairs this computer if it needs to be, then reports on the game until ctx ends. When the
// computer is removed on the website, it starts again with a new pairing.
func run(ctx context.Context, serviceURL, gameURL string, unpair bool) error {
	service, err := newService(serviceURL)
	if err != nil {
		return err
	}
	tokenStore, err := newTokenStore(service.base)
	if err != nil {
		return err
	}

	if unpair {
		if err := tokenStore.Clear(); err != nil {
			return err
		}
		fmt.Println("This computer has forgotten its pairing. Remove it on the website too, or you will get a lost-contact alert.")
		return nil
	}

	game := newGame(gameURL)
	for {
		token, err := loadTokenOrPair(ctx, service, tokenStore)
		if err != nil {
			return err
		}

		say("Connected to %s. Press Ctrl+C to stop.", service.base)
		err = watch(ctx, game, service, token, say)
		if !errors.Is(err, errUnpaired) {
			return err
		}

		say("This computer was removed on the website.")
		if err := tokenStore.Clear(); err != nil {
			return err
		}
	}
}

// loadTokenOrPair returns the saved token. When there is none, it pairs this computer and saves
// the token it gets.
func loadTokenOrPair(ctx context.Context, service *Service, tokenStore *TokenStore) (string, error) {
	savedToken, err := tokenStore.Load()
	if err != nil {
		return "", fmt.Errorf("can't read the saved pairing: %w", err)
	}
	if savedToken != "" {
		return savedToken, nil
	}

	newToken, err := pair(ctx, service)
	if err != nil {
		return "", err
	}
	if err := tokenStore.Save(newToken); err != nil {
		return "", fmt.Errorf("can't save the pairing: %w", err)
	}
	return newToken, nil
}

// pair shows a code and waits until a signed-in player enters it. Expired codes are replaced.
// It returns this computer's token.
func pair(ctx context.Context, service *Service) (string, error) {
	// Without a host name the service still accepts the request, so the error doesn't matter.
	hostname, _ := os.Hostname()
	request := PairStartRequest{
		// macOS adds ".local" to the name the player gave the computer.
		ComputerName: strings.TrimSuffix(hostname, ".local"),
		Platform:     platform(),
		AppVersion:   version,
	}

	for {
		pairing, err := service.StartPairing(ctx, request)
		if err != nil {
			return "", err
		}
		fmt.Printf("\nTo connect this computer, open  %s\nand enter the code              %s\n\n", clean(pairing.VerifyURL), clean(pairing.Code))
		say("Waiting for the code to be entered. It works for %d minutes.", pairing.ExpiresInS/60)

		token, err := waitForCode(ctx, service, pairing)
		if err != nil {
			return "", err
		}
		if token != "" {
			say("Paired.")
			return token, nil
		}
		say("That code has expired. Here is a new one.")
	}
}

// waitForCode asks the service again and again whether the player has entered the code. It
// returns this computer's token, or "" when the code expired first. The only error is that ctx
// ended.
func waitForCode(ctx context.Context, service *Service, pairing PairStartResponse) (string, error) {
	pollInterval := time.Duration(max(pairing.PollIntervalS, 1)) * time.Second
	// A little past the end, so the service is the one to say it has expired.
	deadline := time.Now().Add(time.Duration(pairing.ExpiresInS)*time.Second + time.Minute)

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(pollInterval):
		}

		answer, err := service.PollPairing(ctx, pairing.PollToken)
		// A failed request is only a hiccup; the code is still good.
		answered := err == nil
		if answered && answer.Status == "paired" && answer.Token != "" {
			return answer.Token, nil
		}
		if answered && answer.Status == "expired" {
			return "", nil
		}
		if time.Now().After(deadline) {
			return "", nil
		}
	}
}

// platform names the operating system the way the service does. It matches the platforms in
// packages/protocol.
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

// newRunID returns a random name for this run of the companion.
func newRunID() string { return rand.Text() }

// clean drops control characters from text that came from elsewhere before it is printed, so it
// can't move the cursor or change colors in the player's terminal.
func clean(text string) string {
	dropControlCharacters := func(character rune) rune {
		if unicode.IsControl(character) {
			// strings.Map leaves out characters for which it gets a negative value.
			return -1
		}
		return character
	}
	return strings.Map(dropControlCharacters, text)
}
