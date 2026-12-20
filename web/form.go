package web

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"net/mail"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// TODO: Interface vs. registering Parse/String functions for type?
type FormField interface {
	Parse(val string) error
}

type FormSelect struct {
	Value   string
	Options []string
}

// TODO: Requiring a non-pointer receiver for the template is kinda
// weird. Maybe we can improve this.
func (fs FormSelect) String() string {
	return fs.Value
}

func (fs *FormSelect) Parse(val string) error {
	fs.Value = val
	return nil
}

type Date time.Time

func (d Date) String() string {
	return time.Time(d).Format(time.DateOnly)
}

func (d *Date) Parse(val string) error {
	t, err := time.Parse(time.DateOnly, val)
	if err != nil {
		return err
	}

	*d = Date(t)
	return nil
}

type Email mail.Address

func (em Email) String() string {
	return em.Address
}

func (em *Email) Parse(val string) error {
	m, err := mail.ParseAddress(val)
	if err != nil {
		return err
	}

	*em = Email(*m)
	return nil
}

var typeMap = map[reflect.Type]func(data any) string{}

func RegisterTypeFunc[T any](f func(data T) string) {
	typeMap[reflect.TypeFor[T]()] = func(d any) string {
		data := d.(T)
		return f(data)
	}
}

func RegisterType[T any](templ string) {
	RegisterTypeFunc[T](func(data T) string {
		return templ
	})
}

func init() {
	RegisterType[int](`<input id="{{.ID}}" name="{{.ID}}" type="number" value="{{.Value}}" />`)
	RegisterType[int64](`<input id="{{.ID}}" name="{{.ID}}" type="number" value="{{.Value}}" />`)
	RegisterType[string](`<input id="{{.ID}}" name="{{.ID}}" type="text" value="{{.Value}}" />`)
	RegisterType[Date](`<input id="{{.ID}}" name="{{.ID}}" type="date" value="{{.Value}}" />`)
	RegisterType[time.Time](`<input id="{{.ID}}" name="{{.ID}}" type="datetime-local" value="{{.Value}}" />`)
	RegisterType[FormSelect](
		`<select id="{{.ID}}" name="{{.ID}}">
  {{$value := .Value.Value}}
  {{range .Value.Options}}
  <option value="{{.}}" {{if eq . $value}}selected{{end}}>{{.}}</option>
  {{end}}
</select>`)
	RegisterType[Email](`<input id="{{.ID}}" name="{{.ID}}" type="email" value="{{.Value}}" />`)
}

type fieldID string

type formField struct {
	ID    fieldID
	Value any
}

// TODO: The form action should probably be an absolute path, otherwise weird things can happen.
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

		templFunc, ok := typeMap[f.Type]
		if !ok {
			err := fmt.Errorf("automatic form generation is only supported for registered types: field=%q type=%q", id, f.Type.Name())
			panic(err)
		}

		fmt.Fprintf(b, `{{with .%s }}`, f.Name)
		b.WriteString("\n")
		b.WriteString(`<label for="{{.ID}}">{{.ID}}</label>`)
		b.WriteString("\n")
		b.WriteString(templFunc(fVal.Interface()))
		b.WriteString("\n")
		b.WriteString("{{end}}\n")

		fields[f.Name] = formField{
			ID:    fieldID(id),
			Value: fVal.Interface(),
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

func ParseForm(r *http.Request, target any) error {
	if target == nil {
		panic("parse form: target cannot be nil")
	}

	val := reflect.ValueOf(target)
	typ := val.Type()
	if typ.Kind() != reflect.Pointer {
		err := fmt.Errorf("form parsing target must be a pointer: target=%T",
			target)
		panic(err)
	}

	targetType := typ.Elem()
	if targetType.Kind() != reflect.Struct {
		err := fmt.Errorf("form parsing target must be a struct pointer: target=%T",
			target)
		panic(err)
	}

	if err := r.ParseForm(); err != nil {
		return fmt.Errorf("form parsing: err=%w", err)
	}

	formData := r.PostForm
	tName := targetType.Name()
	targetVal := val.Elem()
	formFieldType := reflect.TypeFor[FormField]()

	for f, fVal := range targetVal.Fields() {
		id := tName + "." + f.Name
		fmt.Println(id)
		rawVal := formData[id][0]

		fRef := fVal.Addr()
		if fRef.Type().Implements(formFieldType) {
			ff := fRef.Interface().(FormField)
			if err := ff.Parse(rawVal); err != nil {
				return fmt.Errorf("form parsing failed: field=%q value=%q err=%w",
					id, rawVal, err)
			}
			continue
		}

		switch fVal.Kind() {
		case reflect.String:
			fVal.SetString(rawVal)
		case reflect.Int | reflect.Int64:
			v, err := strconv.ParseInt(rawVal, 10, 64)
			if err != nil {
				return fmt.Errorf("form parsing failed: field=%q, value=%q",
					id, rawVal)
			}
			fVal.SetInt(v)
		case reflect.Struct:
			err := fmt.Errorf("form parsing is only supported for structs implementing the FormField interface: field=%q", id)
			panic(err)
		default:
			fmt.Println(fVal.Kind())
			err := fmt.Errorf("form parsing is not supported for this type: field=%q", id)
			panic(err)
		}
	}

	return nil
}
