package web

import (
	"bytes"
	"fmt"
	"html/template"
	"reflect"
	"strings"
)

type FormSelect struct {
	Val     string
	Options []string
}

var typeMap = map[reflect.Type]string{
	reflect.TypeFor[int]():    `<input id="{{.ID}}" name="{{.ID}}" type="number" value="{{.Value}}" />`,
	reflect.TypeFor[int64]():  `<input id="{{.ID}}" name="{{.ID}}" type="number" value="{{.Value}}" />`,
	reflect.TypeFor[string](): `<input id="{{.ID}}" name="{{.ID}}" type="text" value="{{.Value}}" />`,
}

func RegisterType[T any](templ string) {
	typeMap[reflect.TypeFor[T]()] = templ
}

type fieldID string

type formField struct {
	ID    fieldID
	Value any
}

func formFieldsFor(data any) template.HTML {
	val := reflect.ValueOf(data)
	typ := val.Type()
	tName := typ.Name()

	if typ.Kind() != reflect.Struct {
		err := fmt.Errorf("automatic form generation is only supported for structs: type=%q", typ.Kind())
		panic(err)
	}

	fields := map[string]formField{}
	b := &strings.Builder{}

	for f, fVal := range val.Fields() {
		id := tName + "." + f.Name

		templ, ok := typeMap[f.Type]
		if !ok {
			err := fmt.Errorf("automatic form generation is only supported for registered types: field=%q type=%q", id, f.Type.Name())
			panic(err)
		}

		fmt.Fprintf(b, `{{with .%s }}`, f.Name)
		b.WriteString("\n")
		b.WriteString(`<label for="{{.ID}}">{{.ID}}</label>`)
		b.WriteString("\n")
		b.WriteString(templ)
		b.WriteString("\n")
		b.WriteString("{{end}}\n")

		fields[f.Name] = formField{
			ID:    fieldID(id),
			Value: fVal,
		}
	}

	templ := template.New(tName)
	if _, err := templ.Parse(b.String()); err != nil {
		err = fmt.Errorf("automatic form generation failed: err=%w", err)
		panic(err)
	}

	buf := &bytes.Buffer{}
	if err := templ.Execute(buf, fields); err != nil {
		err = fmt.Errorf("automatic form generation failed: err=%w", err)
		panic(err)
	}

	return template.HTML(buf.String())
}
