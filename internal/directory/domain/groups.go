package domain

// ParticipantGroup описывает доступ в выбранном проекте и доступность управления составом.
type ParticipantGroup struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Role         *string `json:"role"`
	Editable     bool    `json:"editable"`
	MemberCount  int     `json:"memberCount"`
	ProjectCount int     `json:"projectCount"`
}

type GroupParticipant struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account string `json:"account"`
	Role    string `json:"role"`
}

type GroupChange struct {
	Action  string
	GroupID string
	Name    string
	Role    string
	Account string
	UserID  string
}
