package secrets

// New opens the store in dir, usually
// "/Library/Application Support/Cave VPN/secrets".
//
// The key is an item of the system keychain. It protects a copy of the folder
// and separates accounts. An administrator of this Mac can open it.
func New(dir string) *Store { return newStore(dir, &keychain{path: systemKeychain, run: runSecurity}) }
