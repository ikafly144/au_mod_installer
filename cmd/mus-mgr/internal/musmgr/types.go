package musmgr

type parsedFile struct {
	Filename       string
	URLs           []string
	Type           string
	ExtractPath    *string
	TargetPlatform string
	ExpectedSHA256 string
}
