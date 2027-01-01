package trust

// Isolate keeps the compiled root of trust, as on a machine without a network.
func Isolate(verifier *Verifier) {
	verifier.refresh = nil
}
