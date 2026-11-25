package constants

const (
	ComponentName    = "tuf"
	DeploymentName   = "tuf"
	RBACName         = "tuf"
	PortName         = "http"
	Port             = 8080
	InitJobName      = "tuf-repository-init"
	MigrationJobName = "tuf-repository-migration"
	RBACInitJobName  = "tuf-repository-init"
	ContainerName    = "tuf-server"
	VolumeName       = "repository"
	// +deprecated: use TrustRootSynced instead
	RepositoryCondition = "repository"

	RepositoryVersionAnnotation = "rhtas.redhat.com/tuf-version"
	TufVersionV1                = "v1"
	OperatorName                = "rhtas.redhat.com"
)

const (
	TrustRootSynced = "trustroot-synced"
	SyncInProgress  = "syncInProgress"
	Synchronized    = "synchronized"
	Unknown         = "unknown"
)
