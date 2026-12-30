package secrets

// New opens the store in dir, usually
// "/Library/Application Support/Cave VPN/secrets".
//
// The key is an item of the system keychain. It protects a copy of the folder that
// leaves this Mac. Every account of this Mac can ask for it, so what keeps the
// accounts apart are the rights of the folder, which only root opens.
func New(dir string) *Store { return newStore(dir, &keychain{path: systemKeychain, run: runSecurity}) }
