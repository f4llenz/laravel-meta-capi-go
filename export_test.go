package metacapi

// Test access to unexported names.
var (
	States    = states
	Countries = countries
	Genders   = genders

	// NormalizeIn and HashIn are Normalize and Hash with the current year given.
	NormalizeIn = normalize
	HashIn      = hash
)
