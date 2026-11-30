package dataaccess

import "github.com/hman-pro/projectlens/internal/config"

// argGetContainer marks the .NET GetContainer getter, whose container is
// argument 1 when it has two arguments (database, container) and 0 otherwise.
const argGetContainer = -1

// builtinGetters are the container getters a kind has without a declaration
// (research R11).
var builtinGetters = map[string][]getter{
	config.BuiltinDataKindCosmos: {
		{call: "get_container_client", arg: 0},
		{call: "GetContainer", arg: argGetContainer},
	},
}

// builtinSDK are the SDK method directions a kind has without a declaration
// (research R11): Python and .NET Cosmos DB SDK names together.
var builtinSDK = map[string]map[string]string{
	config.BuiltinDataKindCosmos: directions(
		[]string{
			"read_item", "query_items", "read_all_items", "query_items_change_feed",
			"ReadItemAsync", "ReadItemStreamAsync", "ReadManyItemsAsync", "GetItemQueryIterator",
			"GetItemQueryStreamIterator", "GetItemLinqQueryable", "GetChangeFeedIterator",
		},
		[]string{
			"create_item", "upsert_item", "replace_item", "patch_item", "delete_item",
			"delete_all_items_by_partition_key", "CreateItemAsync", "UpsertItemAsync",
			"ReplaceItemAsync", "PatchItemAsync", "DeleteItemAsync", "CreateItemStreamAsync",
			"UpsertItemStreamAsync", "ReplaceItemStreamAsync", "DeleteItemStreamAsync",
			"DeleteAllItemsByPartitionKeyStreamAsync", "CreateTransactionalBatch",
		},
	),
}

// directions maps each name to read, write, or readwrite when it is in both.
func directions(read, write []string) map[string]string {
	out := make(map[string]string, len(read)+len(write))
	for _, n := range read {
		out[n] = DirRead
	}
	for _, n := range write {
		if out[n] == DirRead {
			out[n] = DirReadWrite
		} else {
			out[n] = DirWrite
		}
	}
	return out
}
