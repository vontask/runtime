package patch

// MeasureLoss counts the values of before, and those that after no longer has anywhere beneath the same keys. A list
// counts as one value for each item, so shortening it loses values and changing one does not.
func MeasureLoss(format Format, before []byte, after []byte) (lost int, total int, err error) {
	source, err := parseDocument(format, before)

	if err != nil {
		return 0, 0, err
	}

	target, err := parseDocument(format, after)

	if err != nil {
		return 0, 0, err
	}

	lost, total = compareLoss(source.tree(), target.tree())

	return lost, total, nil
}

func compareLoss(source *node, target *node) (lost int, total int) {
	switch source.kind {
	case kindMapping:
		for _, field := range source.present() {
			var other *node

			if target != nil && target.kind == kindMapping {
				other = target.lookup(field.name)
			}

			missing, counted := compareLoss(field.value, other)

			lost += missing
			total += counted
		}
	case kindList:
		total = max(1, len(source.items))

		if target != nil && target.kind == kindList {
			return max(0, len(source.items)-len(target.items)), total
		}
	default:
		total = 1
	}

	if target == nil && source.kind != kindMapping {
		lost = total
	}

	return lost, total
}
