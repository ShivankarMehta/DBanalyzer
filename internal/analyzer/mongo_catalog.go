package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func normalizeBSON(value any) any {
	switch value := value.(type) {
	case bson.D:
		doc := record{}
		for _, item := range value {
			doc[item.Key] = normalizeBSON(item.Value)
		}
		return doc
	case bson.M:
		doc := record{}
		for name, child := range value {
			doc[name] = normalizeBSON(child)
		}
		return doc
	case bson.A:
		entries := make([]any, len(value))
		for i, child := range value {
			entries[i] = normalizeBSON(child)
		}
		return entries
	default:
		return value
	}
}

func documentType(value any) string {
	switch value.(type) {
	case record:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case int32:
		return "int"
	case int64:
		return "long"
	case float64:
		return "double"
	case bool:
		return "bool"
	case nil:
		return "null"
	case bson.ObjectID:
		return "objectId"
	case bson.DateTime:
		return "date"
	case bson.Decimal128:
		return "decimal"
	case bson.Binary:
		return "binData"
	default:
		return fmt.Sprintf("%T", value)
	}
}

func extendPath(path []string, name string) []string {
	return append(append([]string{}, path...), name)
}

func pathKey(path []string) string {
	key, _ := json.Marshal(path)
	return string(key)
}

func mongoField(path []string, source string) record {
	return record{"name": strings.ReplaceAll(strings.Join(path, "."), ".[]", "[]"), "path": path, "source": source}
}

func declaredMongoFields(schema record, path []string, fields map[string]record) {
	if len(path) >= 8 {
		return
	}
	properties, _ := schema["properties"].(record)
	required, _ := schema["required"].([]any)
	for name, value := range properties {
		rule, ok := value.(record)
		if !ok {
			continue
		}
		fieldPath := extendPath(path, name)
		field := mongoField(fieldPath, "validator")
		if description, ok := rule["description"].(string); ok && description != "" {
			field["description"] = description
		}
		for _, key := range required {
			if key == name {
				field["required"] = true
				break
			}
		}
		kind := rule["bsonType"]
		if kind == nil {
			kind = rule["type"]
		}
		switch kind := kind.(type) {
		case string:
			field["type"] = kind
		case []any:
			types := make([]string, 0, len(kind))
			for _, item := range kind {
				if name, ok := item.(string); ok {
					types = append(types, name)
				}
			}
			field["type"] = strings.Join(types, " | ")
		default:
			field["type"] = "unspecified"
		}
		fields[pathKey(fieldPath)] = field
		declaredMongoFields(rule, fieldPath, fields)
		items, _ := rule["items"].(record)
		declaredMongoFields(items, extendPath(fieldPath, "[]"), fields)
	}
}

type observedMongoField struct {
	path  []string
	types map[string]bool
}

func observeMongo(value any, path []string, observed map[string]observedMongoField) {
	if len(path) > 8 {
		return
	}
	if len(path) > 0 {
		key := pathKey(path)
		field, ok := observed[key]
		if !ok {
			field = observedMongoField{path: path, types: map[string]bool{}}
			observed[key] = field
		}
		field.types[documentType(value)] = true
	}
	switch value := value.(type) {
	case record:
		for key, child := range value {
			observeMongo(child, extendPath(path, key), observed)
		}
	case []any:
		for _, child := range value[:min(20, len(value))] {
			observeMongo(child, extendPath(path, "[]"), observed)
		}
	}
}

func openMongo(config connection) (*mongo.Client, error) {
	if config.Database == "" || !(strings.HasPrefix(config.URI, "mongodb://") || strings.HasPrefix(config.URI, "mongodb+srv://")) {
		return nil, errors.New("invalid MongoDB connection settings")
	}
	return mongo.Connect(options.Client().ApplyURI(config.URI).SetAppName("Database Analyzer").
		SetConnectTimeout(5 * time.Second).SetServerSelectionTimeout(5 * time.Second).SetTimeout(10 * time.Second).
		SetMaxPoolSize(sourcePoolSize).SetMaxConnIdleTime(2 * time.Minute))
}

func inspectMongo(ctx context.Context, config connection) ([]object, error) {
	client, release, err := leaseMongo(ctx, config)
	if err != nil {
		return nil, err
	}
	defer release()
	db := client.Database(config.Database)
	entries, err := db.ListCollectionSpecifications(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	objects := []object{}
	for _, entry := range entries {
		obj := newObject(entry.Name, entry.Type)
		declared := map[string]record{}
		if raw, err := entry.Options.LookupErr("validator"); err == nil {
			var validatorDoc bson.D
			if err := raw.Unmarshal(&validatorDoc); err != nil {
				return nil, err
			}
			validator := normalizeBSON(validatorDoc).(record)
			obj.Validator = validator
			schema, _ := validator["$jsonSchema"].(record)
			obj.Description, _ = schema["description"].(string)
			declaredMongoFields(schema, nil, declared)
		}
		if entry.Type != "view" {
			coll := db.Collection(entry.Name)
			cursor, err := coll.Indexes().List(ctx)
			if err != nil {
				return nil, err
			}
			var indexes []struct {
				Name   string
				Key    bson.D
				Unique bool
			}
			if err := cursor.All(ctx, &indexes); err != nil {
				return nil, err
			}
			for _, index := range indexes {
				keys := make([][]any, 0, len(index.Key))
				for _, key := range index.Key {
					keys = append(keys, []any{key.Key, key.Value})
				}
				obj.Indexes = append(obj.Indexes, record{"name": index.Name, "keys": keys, "is_unique": index.Unique || index.Name == "_id_"})
			}
			if config.Sample {
				sampleCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := sampleMongo(sampleCtx, coll, &obj, declared)
				cancel()
				if err != nil {
					return nil, err
				}
			}
		}
		for _, field := range declared {
			obj.Fields = append(obj.Fields, field)
		}
		sort.Slice(obj.Fields, func(i, j int) bool {
			return pathKey(obj.Fields[i]["path"].([]string)) < pathKey(obj.Fields[j]["path"].([]string))
		})
		objects = append(objects, obj)
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].Name < objects[j].Name })
	return objects, nil
}

func sampleMongo(ctx context.Context, coll *mongo.Collection, obj *object, declared map[string]record) error {
	cursor, err := coll.Find(ctx, bson.D{}, options.Find().SetLimit(20))
	if err != nil {
		return err
	}
	defer cursor.Close(ctx)
	observed := map[string]observedMongoField{}
	count := 0
	for cursor.Next(ctx) {
		var document bson.D
		if err := cursor.Decode(&document); err != nil {
			return err
		}
		observeMongo(normalizeBSON(document), nil, observed)
		count++
	}
	if err := cursor.Err(); err != nil {
		return err
	}
	obj.SampleCount = &count
	for key, observedField := range observed {
		types := make([]string, 0, len(observedField.types))
		for name := range observedField.types {
			types = append(types, name)
		}
		sort.Strings(types)
		kind := strings.Join(types, " | ")
		if field, ok := declared[key]; ok {
			field["observed_type"] = kind
		} else {
			field := mongoField(observedField.path, "sample")
			field["type"] = kind
			declared[key] = field
		}
	}
	return nil
}
