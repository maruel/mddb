// Command gen-contracts generates mddb's TypeScript SDK, API reference, and storage schemas.
//
// It runs from backend/internal/server, through go generate there.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/maruel/apisdkgen"
	configv1 "github.com/maruel/mddb/backend/cmd/mddb/data/v1"
	jsonldbv1 "github.com/maruel/mddb/backend/internal/jsonldb/data/v1"
	notionv1 "github.com/maruel/mddb/backend/internal/notion/data/v1"
	serverv2 "github.com/maruel/mddb/backend/internal/server/data/v2"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
)

func main() {
	if err := generate(); err != nil {
		fmt.Fprintln(os.Stderr, "gen-contracts:", err)
		os.Exit(1)
	}
}

func generate() error {
	check := flag.Bool("check", false, "verify generated files without writing them")
	flag.Parse()
	api := apisdkgen.NewAPI("../../../sdk/mddb", "MDDBSDK",
		apisdkgen.NewVersion("v1", "dto/v1", dto.SDKAPI))
	api.Languages = []apisdkgen.Language{apisdkgen.TypeScript}
	// The schema.json of each persisted data/vN package.
	schemas := []apisdkgen.StorageSchema{
		apisdkgen.NewStorageSchema("../../cmd/mddb/data/v1/schema.json", configv1.Storage),
		apisdkgen.NewStorageSchema("../jsonldb/data/v1/schema.json", jsonldbv1.Storage),
		apisdkgen.NewStorageSchema("../notion/data/v1/schema.json", notionv1.Storage),
		apisdkgen.NewStorageSchema("data/v2/schema.json", serverv2.Storage),
		apisdkgen.NewStorageSchema("../storage/content/data/v1/schema.json", contentv1.Storage),
		apisdkgen.NewStorageSchema("../storage/data/v1/schema.json", storagev1.Storage),
		apisdkgen.NewStorageSchema("../storage/identity/data/v1/schema.json", identityv1.Storage),
	}
	if *check {
		errs := make([]error, len(schemas)+1)
		errs[0] = api.Verify()
		for i := range schemas {
			errs[i+1] = schemas[i].Verify()
		}
		return errors.Join(errs...)
	}
	if err := api.Generate(); err != nil {
		return err
	}
	for i := range schemas {
		if err := schemas[i].Generate(); err != nil {
			return err
		}
	}
	return nil
}
