package extract

// MaxPages is how many pages of a PDF this extractor reads: a PDF whose
// text came back with this many pages may have more (the Copilot's
// read_file then says so and points to the book tools).
func (x *Extractor) MaxPages() int { return x.maxPages }
