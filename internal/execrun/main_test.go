package execrun

// Most tests drive a run that is reviewed before each push, as every run was
// before a run could go on by itself. goeson_test.go drives the default.
func init() { defaultReview = ReviewBeforePush }
