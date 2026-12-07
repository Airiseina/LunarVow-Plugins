package sources

import "context"

// XOptions is deliberately stable; no cookie, proxy or network is used yet.
type XOptions struct {
	Enabled               bool
	Proxy, AuthToken, CT0 string
	Lists, Users          []string
}

func FetchX(_ context.Context, _ XOptions) ([]Item, error) { return []Item{}, nil }
