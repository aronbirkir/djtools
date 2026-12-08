package main

import (
	"fmt"
	"image"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/aronbirkir/djtools/internal/enrich"
)

func (v *enrichView) Layout(gtx C, th *material.Theme) D {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					l := material.H5(th, "Enrich")
					l.Font.Weight = font.Bold
					return l.Layout(gtx)
				}),
				vspace(2),
				layout.Rigid(label(th, "Fill in a missing or generic genre, label and year from Discogs. Tags are written to the MP3 files, never to rekordbox.", pal.Muted)),
			)
		}),
		vspace(18),
		layout.Rigid(func(gtx C) D { return v.layoutInputs(gtx, th) }),
		vspace(16),
		layout.Flexed(1, func(gtx C) D { return v.layoutResults(gtx, th) }),
		layout.Rigid(func(gtx C) D {
			msg, c := v.status()
			if msg == "" {
				return D{}
			}
			return layout.Inset{Top: 10}.Layout(gtx, func(gtx C) D {
				l := material.Body2(th, msg)
				l.Color = c
				l.MaxLines = 3
				return l.Layout(gtx)
			})
		}),
	)
}

func (v *enrichView) layoutInputs(gtx C, th *material.Theme) D {
	busy := v.state.busy()
	return card(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				xml, music := v.paths()
				l := material.Caption(th, fmt.Sprintf("Library: %s   ·   Music: %s   ·   set on the Rekordbox Prune screen",
					enrich.Printable(xml), enrich.Printable(music)))
				l.Color = pal.Muted
				l.MaxLines = 2
				return l.Layout(gtx)
			}),
			vspace(12),
			layout.Rigid(fieldLabel(th, "Only this folder (optional)")),
			vspace(6),
			layout.Rigid(func(gtx C) D {
				// The Look up button stays live while looking up: it is Stop then.
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						if busy {
							gtx = gtx.Disabled()
						}
						return input(gtx, th, &v.folder, "the whole music folder")
					}),
					hspace(8),
					layout.Rigid(func(gtx C) D {
						if busy || v.browsing {
							gtx = gtx.Disabled()
						}
						return button(th, &v.browseBtn, "Browse…", false)(gtx)
					}),
					hspace(8),
					layout.Rigid(func(gtx C) D {
						text := "Look up"
						switch {
						case v.state.phase == enrichLooking:
							text = "Stop"
						case !v.canLookup():
							gtx = gtx.Disabled()
						}
						return button(th, &v.lookBtn, text, true)(gtx)
					}),
				)
			}),
			vspace(12),
			layout.Rigid(func(gtx C) D {
				if busy {
					gtx = gtx.Disabled()
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(material.CheckBox(th, &v.fieldGenre, "Genre").Layout),
					hspace(14),
					layout.Rigid(material.CheckBox(th, &v.fieldLabel, "Label").Layout),
					hspace(14),
					layout.Rigid(material.CheckBox(th, &v.fieldYear, "Year").Layout),
					hspace(24),
					layout.Rigid(label(th, "Stop at", pal.Muted)),
					hspace(8),
					layout.Rigid(func(gtx C) D {
						w := gtx.Dp(unit.Dp(90))
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = w, w
						return input(gtx, th, &v.limit, "no limit")
					}),
					hspace(8),
					layout.Rigid(label(th, "updates", pal.Muted)),
				)
			}),
			vspace(12),
			layout.Rigid(func(gtx C) D { return v.layoutToken(gtx, th) }),
		)
	})
}

// layoutToken says where the token comes from, and takes a new one when
// there is none or Discogs rejected the one in use. The token is never drawn.
func (v *enrichView) layoutToken(gtx C, th *material.Theme) D {
	if v.state.busy() || v.tokenBusy {
		gtx = gtx.Disabled()
	}
	switch {
	case v.tokenFromEnv:
		return label(th, "Discogs token: from "+enrich.TokenEnv+".", pal.Muted)(gtx)
	case v.token != "" && !v.state.tokenRejected:
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(label(th, "Discogs token: saved in the Keychain.", pal.Muted)),
			hspace(10),
			layout.Rigid(button(th, &v.removeTokenBtn, "Remove", false)),
		)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D { return input(gtx, th, &v.tokenEd, "Paste your Discogs token") }),
		hspace(8),
		layout.Rigid(button(th, &v.saveTokenBtn, "Save token", false)),
		layout.Rigid(func(gtx C) D {
			if v.token == "" {
				return D{}
			}
			return layout.Inset{Left: 8}.Layout(gtx, button(th, &v.removeTokenBtn, "Remove", false))
		}),
	)
}

func (v *enrichView) layoutResults(gtx C, th *material.Theme) D {
	gtx.Constraints.Min = gtx.Constraints.Max
	return card(gtx, func(gtx C) D {
		gtx.Constraints.Min = gtx.Constraints.Max
		p := v.state.plan
		if p == nil {
			msg := "Press Look up to see what Discogs has for the tracks with a generic or missing genre.\nNothing is written until you confirm."
			if v.state.phase == enrichLooking {
				msg = "Looking tracks up…"
			}
			return centered(gtx, th, msg)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						labels := []string{
							fmt.Sprintf("Matches (%d)", len(v.state.rows)),
							fmt.Sprintf("Not matched (%d)", len(p.Skipped)+len(p.Failed)),
						}
						return segmented(gtx, th, v.tabs[:], labels, v.tab)
					}),
					layout.Flexed(1, layout.Spacer{}.Layout),
					layout.Rigid(func(gtx C) D { return v.layoutWriteButton(gtx, th) }),
				)
			}),
			vspace(12),
			layout.Rigid(divider),
			layout.Flexed(1, func(gtx C) D { return v.layoutList(gtx, th, p) }),
		)
	})
}

// layoutWriteButton writes the ticked rows; while they are written it stops
// the run before the next file.
func (v *enrichView) layoutWriteButton(gtx C, th *material.Theme) D {
	n := len(v.state.ticked())
	text := "Write tags"
	switch {
	case v.state.phase == enrichWriting:
		text = "Stop"
	case n > 0:
		text = fmt.Sprintf("Write tags to %d files", n)
		if !v.state.canWrite() {
			gtx = gtx.Disabled()
		}
	default:
		gtx = gtx.Disabled()
	}
	return button(th, &v.writeBtn, text, true)(gtx)
}

func (v *enrichView) layoutList(gtx C, th *material.Theme, p *enrich.Plan) D {
	if v.tab == tabNotMatched {
		rest := append(append([]enrich.Skip{}, p.Skipped...), p.Failed...)
		if len(rest) == 0 {
			return centered(gtx, th, "Every track looked up had a match.")
		}
		return material.List(th, &v.list).Layout(gtx, len(rest), func(gtx C, i int) D {
			s := rest[i]
			return stripedRow(gtx, i, func(gtx C) D {
				return columnsRow(gtx, th, cell(th, enrich.Printable(s.Name), pal.Fg), cell(th, enrich.Printable(s.Reason), pal.Muted), false)
			})
		})
	}
	if len(v.state.rows) == 0 || len(v.ticks) != len(v.state.rows) {
		return centered(gtx, th, "Nothing to update.")
	}
	return material.List(th, &v.list).Layout(gtx, len(v.state.rows), func(gtx C, i int) D {
		return v.layoutRow(gtx, th, i)
	})
}

// layoutRow is one proposed change: a tick box, a Play button, the track,
// what would change and the band. Under it come the styles to choose from,
// when the release offered more than one, and the note or the reason the row
// cannot be written.
func (v *enrichView) layoutRow(gtx C, th *material.Theme, i int) D {
	r := v.state.rows[i]
	e := r.entry
	genre, rest := changeText(e)
	live := v.state.phase == enrichLooked && r.blocked == ""
	under, underColor := enrich.Printable(e.Note), pal.Muted
	if r.blocked != "" {
		under, underColor = "Cannot be written: "+enrich.Printable(r.blocked), pal.Error
	}
	tickWidth := gtx.Dp(unit.Dp(40))
	indent := unit.Dp(40)
	playing := v.isPlaying(e.Path)
	return stripedRow(gtx, i, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = tickWidth, tickWidth
						if r.blocked != "" {
							return D{Size: image.Pt(tickWidth, 0)}
						}
						// Behind the dialog and while writing the tick
						// stays in view, but cannot be changed.
						if !live {
							gtx = gtx.Disabled()
						}
						return material.CheckBox(th, &v.ticks[i], "").Layout(gtx)
					}),
					layout.Rigid(func(gtx C) D {
						if !v.player.Available() {
							return D{}
						}
						if v.state.phase != enrichLooked {
							gtx = gtx.Disabled()
						}
						text := "Play"
						if playing {
							text = "Stop"
						}
						return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D {
							return chip(gtx, th, &v.playBtns[i], text, playing)
						})
					}),
					layout.Rigid(func(gtx C) D {
						if !playing {
							return D{}
						}
						return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D {
							return chip(gtx, th, &v.skipBtn, fmt.Sprintf("+%ds", skipSeconds), false)
						})
					}),
					layout.Flexed(4, cell(th, enrich.Printable(e.Artist+" - "+e.Title), pal.Fg)),
					hspace(12),
					layout.Flexed(4, func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								if genre == "" {
									return D{}
								}
								gtx.Constraints.Min.X = 0
								return cell(th, genre, pal.Fg)(gtx)
							}),
							hspace(10),
							layout.Flexed(1, cell(th, rest, pal.Muted)),
						)
					}),
					hspace(12),
					layout.Rigid(func(gtx C) D {
						w := gtx.Dp(unit.Dp(70))
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = w, w
						c := pal.Muted
						if e.Band == enrich.BandStrong {
							c = pal.Success
						}
						return cell(th, e.Band.String(), c)(gtx)
					}),
				)
			}),
			layout.Rigid(func(gtx C) D {
				// One style is no choice.
				if len(r.styles) < 2 || r.blocked != "" || len(v.styleBtns[i]) != len(r.styles) {
					return D{}
				}
				if !live {
					gtx = gtx.Disabled()
				}
				chips := []layout.FlexChild{layout.Rigid(label(th, "Genre:", pal.Muted)), hspace(8)}
				for j, style := range r.styles {
					chips = append(chips, layout.Rigid(func(gtx C) D {
						return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D {
							return chip(gtx, th, &v.styleBtns[i][j], enrich.Printable(style), style == e.New.Genre)
						})
					}))
				}
				return layout.Inset{Left: indent, Top: 6}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx, chips...)
				})
			}),
			layout.Rigid(func(gtx C) D {
				if under == "" {
					return D{}
				}
				return layout.Inset{Left: indent, Top: 2}.Layout(gtx, func(gtx C) D {
					l := material.Caption(th, under)
					l.Color = underColor
					l.MaxLines = 2
					return l.Layout(gtx)
				})
			}),
		)
	})
}

// chip is a small button in a row: a style to choose, or Play. on marks the
// one chosen, or the one in use.
func chip(gtx C, th *material.Theme, click *widget.Clickable, text string, on bool) D {
	return material.Clickable(gtx, click, func(gtx C) D {
		gtx.Constraints.Min.X = 0
		bg, fg := pal.Surface2, pal.Fg
		if on {
			bg, fg = pal.Accent, rgb(0xffffff)
		}
		return widget.Border{Color: pal.Border, CornerRadius: unit.Dp(6), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
			return layout.Background{}.Layout(gtx, rounded(bg, 6), func(gtx C) D {
				return layout.Inset{Top: 5, Bottom: 2, Left: 9, Right: 9}.Layout(gtx, func(gtx C) D {
					l := material.Body2(th, text)
					l.TextSize = unit.Sp(13)
					l.Color = fg
					l.MaxLines = 1
					return l.Layout(gtx)
				})
			})
		})
	})
}

func (v *enrichView) layoutModal(gtx C, th *material.Theme) D {
	if v.state.phase != enrichConfirming {
		return D{}
	}
	n, medium := len(v.state.ticked()), v.state.mediumTicked()
	body := "The values shown are written into the MP3 files. Every other tag is kept as it is. rekordbox is not changed: reload the tags there afterwards."
	if medium > 0 {
		body = fmt.Sprintf("%d of them are medium matches you ticked. ", medium) + body
	}
	return modal(gtx, &v.scrim, &v.sink, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				l := material.H6(th, fmt.Sprintf("Write tags to %d files?", n))
				l.Font.Weight = font.SemiBold
				return l.Layout(gtx)
			}),
			vspace(10),
			layout.Rigid(label(th, body, pal.Fg)),
			vspace(18),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, layout.Spacer{}.Layout),
					layout.Rigid(button(th, &v.cancelBtn, "Cancel", false)),
					hspace(8),
					layout.Rigid(button(th, &v.confirmBtn, "Write tags", true)),
				)
			}),
		)
	})
}
