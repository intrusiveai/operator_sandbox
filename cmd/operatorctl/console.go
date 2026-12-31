//go:build linux || darwin

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/console"
	"github.com/intrusiveai/operator_sandbox/internal/credentials"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
)

// dialConsole makes the client for a console. Tests give one that trusts their own.
type dialConsole func(origin, key string) *console.Client

func installedConsole(origin, key string) *console.Client {
	return console.New(origin, key, operatorVersion, nil)
}

// openConsole reads the configuration and the key. Without a configuration file the
// standard console and variable apply; a file that is named must be there.
func openConsole(ctx context.Context, file string, defaults hostconfig.Paths, dial dialConsole) (*console.Client, hostconfig.Config, error) {
	name := cmp.Or(file, defaults.ConfigFile)
	loaded, err := hostconfig.Load(name, defaults)
	config := loaded.Config
	if file == "" && (name == "" || errors.Is(err, os.ErrNotExist)) {
		config, err = hostconfig.Config{Console: hostconfig.DefaultConsole()}, nil
	}
	if err != nil {
		return nil, config, fmt.Errorf("cannot load host configuration: %w", err)
	}
	key, err := consoleKey(ctx, config)
	if err != nil {
		return nil, config, fmt.Errorf("cannot use the console: %w", err)
	}
	return dial(config.Console.URL, key), config, nil
}

func consoleKey(ctx context.Context, config hostconfig.Config) (key string, err error) {
	c := config.Console
	from := "the variable " + c.APIKeyEnvironment
	if c.Authentication == "api-key-env" {
		if key = os.Getenv(c.APIKeyEnvironment); key == "" {
			return "", fmt.Errorf("%s holds no key. Make a key in the console and put it there, or name a stored one in the console section of the Operator configuration", from)
		}
	} else {
		from = "the credential " + c.CredentialID
		stored, err := credentials.Load(config.Credentials.File)
		if err != nil {
			return "", err
		}
		resolver, err := credentials.New(stored, credentials.DefaultFactories())
		if err != nil {
			return "", err
		}
		found, err := resolver.Resolve(ctx, c.CredentialID)
		if err = errors.Join(err, resolver.Close()); err != nil {
			return "", err
		}
		key = found.Value
	}
	// Another secret in its place must not be sent anywhere.
	if !strings.HasPrefix(key, "isk_") || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%s does not hold a key made in the console: those start with isk_", from)
	}
	return key, nil
}
