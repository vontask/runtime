package updater

// WithRepository lets a test pull images from its own registry.
func WithRepository(options DockerOptions, repository string) DockerOptions {
	options.repository = repository

	return options
}
