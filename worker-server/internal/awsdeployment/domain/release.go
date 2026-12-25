package domain

// ReleaseStatus describes the persisted outcome of a deployment attempt.
type ReleaseStatus string

// Type to check the status of the deployment
const (
	StatusPending    ReleaseStatus = "pending"
	StatusLive       ReleaseStatus = "live"
	StatusFailed     ReleaseStatus = "failed"
	StatusRolledback ReleaseStatus = "rolled_back"
)

// Release Type when the deployment is completed constitutes project details
type Release struct {
	DeploymentID        string
	Generation          int64
	Project             string
	Version             int
	OutputURL           string
	ErrorMessage        string
	Type                DeployType // static or dynamic mentioned in domain/request.go
	Digest              string     // dynamic
	Revision            string     // dynamic : revision this deploy created
	PreviousRevision    string     // dynamic : rollback target , "" on the first deploy
	S3Prefix            string     // static
	ArtifactKey         string     // static: retained source for this release
	PreviousArtifactKey string     // static: exact rollback source
	Status              ReleaseStatus
	PreviousVersion     int
}
