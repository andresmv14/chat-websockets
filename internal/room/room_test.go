package room

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSlugID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		nombre  string
		entrada string
		quiero  string
		falla   bool
	}{
		{nombre: "minúsculas y guiones", entrada: "Sala General", quiero: "sala-general"},
		{nombre: "colapsa separadores", entrada: "  chat   de   equipo  ", quiero: "chat-de-equipo"},
		{nombre: "quita acentos y símbolos", entrada: "Programación & Café", quiero: "programaci-n-caf"},
		{nombre: "conserva dígitos", entrada: "sala 42", quiero: "sala-42"},
		{nombre: "sin caracteres usables", entrada: "!!!", falla: true},
		{nombre: "vacío", entrada: "   ", falla: true},
	}

	for _, tc := range tests {
		t.Run(tc.nombre, func(t *testing.T) {
			t.Parallel()

			got, err := SlugID(tc.entrada)
			if tc.falla {
				if !errors.Is(err, ErrInvalidID) {
					t.Fatalf("error = %v, se esperaba ErrInvalidID", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("SlugID: %v", err)
			}
			if got != tc.quiero {
				t.Fatalf("slug = %q, se esperaba %q", got, tc.quiero)
			}
		})
	}
}

// El slug es determinista: dos usuarios que escriben el mismo nombre con

func TestSlugIDEsDeterminista(t *testing.T) {
	t.Parallel()

	uno, err := SlugID("Sala General")
	if err != nil {
		t.Fatalf("SlugID: %v", err)
	}
	dos, err := SlugID("  sala   general ")
	if err != nil {
		t.Fatalf("SlugID: %v", err)
	}
	if uno != dos {
		t.Fatalf("%q != %q", uno, dos)
	}
}

func TestValidID(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"general":                         true,
		"sala-42":                         true,
		"":                                false,
		"General":                         false,
		"con espacio":                     false,
		"con_guion":                       false,
		strings.Repeat("a", MaxNameLen):   true,
		strings.Repeat("a", MaxNameLen+1): false,
	}

	for id, quiero := range tests {
		if got := ValidID(id); got != quiero {
			t.Errorf("ValidID(%q) = %v, se esperaba %v", id, got, quiero)
		}
	}
}

func TestCleanBody(t *testing.T) {
	t.Parallel()

	if got, err := CleanBody("  hola  "); err != nil || got != "hola" {
		t.Fatalf("CleanBody = %q, %v", got, err)
	}
	if _, err := CleanBody("   "); !errors.Is(err, ErrEmptyBody) {
		t.Fatalf("error = %v, se esperaba ErrEmptyBody", err)
	}
	if _, err := CleanBody(strings.Repeat("a", MaxBodyLen+1)); !errors.Is(err, ErrBodyTooLong) {
		t.Fatalf("error = %v, se esperaba ErrBodyTooLong", err)
	}

	if _, err := CleanBody(strings.Repeat("ñ", MaxBodyLen)); err != nil {
		t.Fatalf("un cuerpo de %d runas debería aceptarse: %v", MaxBodyLen, err)
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	creada, err := New("Sala General", 7, time.Now())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if creada.ID != "sala-general" || creada.Name != "Sala General" || creada.CreatedBy != 7 {
		t.Fatalf("sala = %+v", creada)
	}
	if creada.CreatedAt.Location() != time.UTC {
		t.Fatalf("la fecha debería guardarse en UTC: %v", creada.CreatedAt)
	}

	if _, err := New("   ", 1, time.Now()); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("error = %v, se esperaba ErrInvalidName", err)
	}
	if _, err := New(strings.Repeat("a", MaxNameLen+1), 1, time.Now()); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("error = %v, se esperaba ErrInvalidName", err)
	}
}
