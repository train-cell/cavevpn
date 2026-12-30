package windows

// Levels of the connectivity hint of Windows. "Constrained" is what Microsoft
// describes as a network that leads to a sign-in page and nowhere else.
const (
	levelInternet    = 3
	levelConstrained = 4
)

// signInPage is nil when Windows did not say it clearly: a network that leads
// nowhere can have a page or not.
func signInPage(level int32) *bool {
	yes := level == levelConstrained
	if !yes && level != levelInternet {
		return nil
	}
	return &yes
}
