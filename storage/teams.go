package storage

type Team struct {
	ID      uint         `storm:"id,increment" json:"id"`
	Name    string       `json:"name"`
	Scope   string       `json:"scope"`
	Members []TeamMember `json:"members"`
}

type TeamMember struct {
	UserID   uint `json:"userID"`
	ReadOnly bool `json:"readOnly"`
}

type TeamStore interface {
	List() ([]Team, error)
	Get(id uint) (*Team, error)
	Save(team *Team) error
	Delete(id uint) error
}
