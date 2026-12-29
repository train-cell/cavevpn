package relay

// harden has nothing left to do: the parent started the process with the token
// of the Local Service account.
func harden() error { return nil }
