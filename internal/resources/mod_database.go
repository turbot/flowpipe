package resources

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/turbot/pipe-fittings/v2/app_specific_connection"
	"github.com/turbot/pipe-fittings/v2/modconfig"
)

// A mod can name a connection as its database (database = connection.<type>.<name>). The connection is not
// known when the mod is parsed, so pipe-fittings keeps the reference as a plain connection string and does not
// resolve it or report it as a dependency. Both are done here.
const connectionReferencePrefix = "connection."

// ModDefaultDatabase returns the connection string a query step or trigger uses when it sets no database.
func ModDefaultDatabase(mod *modconfig.Mod, evalContext *hcl.EvalContext) (string, error) {
	provider, err := mod.GetDefaultConnectionString(evalContext)
	if err != nil {
		return "", err
	}
	database, err := provider.GetConnectionString()
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(database, connectionReferencePrefix) {
		return database, nil
	}
	provider, err = app_specific_connection.ConnectionStringFromConnectionName(evalContext, database)
	if err != nil {
		return "", err
	}
	return provider.GetConnectionString()
}

// ModConnectionDependsOn returns the connections (as <type>.<name>) the mod's database refers to.
func ModConnectionDependsOn(mod *modconfig.Mod) ([]string, error) {
	dependsOn, err := mod.GetConnectionDependsOn()
	if err != nil || len(dependsOn) > 0 || mod.Database == nil {
		return dependsOn, err
	}
	database, err := mod.Database.GetConnectionString()
	if err != nil {
		return nil, err
	}
	if name, isReference := strings.CutPrefix(database, connectionReferencePrefix); isReference {
		return []string{name}, nil
	}
	return nil, nil
}
