package musmgr

import (
	"fmt"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	gormrepo "github.com/ikafly144/au_mod_installer/v2/server/repository/gorm"
)

type commandFactory struct {
	dbURL *string
}

func newCommandFactory(dbURL *string) *commandFactory {
	return &commandFactory{dbURL: dbURL}
}

func (f *commandFactory) newRepository() (*gormrepo.GormRepository, error) {
	if f == nil || f.dbURL == nil || *f.dbURL == "" {
		return nil, fmt.Errorf("db URL not set")
	}
	db, err := gorm.Open(postgres.Open(*f.dbURL))
	if err != nil {
		return nil, err
	}

	return gormrepo.NewGormRepository(db), nil
}
