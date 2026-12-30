package main

import (
	"fmt"
	"html/template"
	"image"
	"os"
	"strings"

	_ "golang.org/x/image/webp"
)

// shot escribe una captura de static/img con sus variantes, las que haya:
// <name>-light.webp y -dark.webp, y para el móvil <name>-m-light.webp y -dark.
func shot(as assets, name, alt, class string, eager bool) (template.HTML, error) {
	var b strings.Builder
	b.WriteString("<picture>")
	source := func(file, media string) error {
		u, err := as.url(file)
		if err != nil {
			return err
		}
		w, h, err := size(file)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, `<source srcset="%s" media="%s" width="%d" height="%d">`, u, media, w, h)
		return nil
	}
	const mobile, dark = "(max-width: 40rem)", "(prefers-color-scheme: dark)"
	if _, ok := as["img/"+name+"-m-light.webp"]; ok {
		if err := source("img/"+name+"-m-dark.webp", mobile+" and "+dark); err != nil {
			return "", err
		}
		if err := source("img/"+name+"-m-light.webp", mobile); err != nil {
			return "", err
		}
	}
	if err := source("img/"+name+"-dark.webp", dark); err != nil {
		return "", err
	}
	file := "img/" + name + "-light.webp"
	u, err := as.url(file)
	if err != nil {
		return "", err
	}
	w, h, err := size(file)
	if err != nil {
		return "", err
	}
	load := `loading="lazy" decoding="async"`
	if eager {
		load = `fetchpriority="high"`
	}
	fmt.Fprintf(&b, `<img class="%s" src="%s" alt="%s" width="%d" height="%d" %s></picture>`,
		class, u, template.HTMLEscapeString(alt), w, h, load)
	return template.HTML(b.String()), nil
}

// size da el tamaño en CSS: las capturas están al doble.
func size(file string) (int, int, error) {
	f, err := os.Open("static/" + file)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	c, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: %w", file, err)
	}
	return c.Width / 2, c.Height / 2, nil
}
