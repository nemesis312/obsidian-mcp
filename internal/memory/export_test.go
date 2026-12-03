package memory

// SectionStarts returns the start offsets of the level 2 sections called name.
func SectionStarts(body, name string) []int {
	secs, _ := sectionRanges(body, name)
	out := []int{}
	for _, r := range secs {
		out = append(out, r[0])
	}
	return out
}
