package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

func attachmentCmd() *cobra.Command {
	return group(&cobra.Command{Use: "attachment", Short: "Attach files to tickets, list, download and remove them"},
		attachmentAddCmd(), attachmentGetCmd(), attachmentLsCmd(), attachmentRmCmd())
}

func attachmentAddCmd() *cobra.Command {
	var name, ctype string
	cmd := &cobra.Command{Use: "add [id] <file>", Short: "Attach a file to a ticket (default ticket: the one the branch is named after; - reads stdin, with --name)",
		Args: cobra.RangeArgs(1, 2), RunE: func(_ *cobra.Command, a []string) error {
			if _, _, err := model.SplitID(a[0]); len(a) == 1 && err == nil {
				if _, statErr := os.Stat(a[0]); statErr != nil {
					return fmt.Errorf("missing file: qt attachment add %s <file>", a[0])
				}
			}
			id, err := ticketArg(a[:len(a)-1])
			if err != nil {
				return err
			}
			file := a[len(a)-1]
			var r io.Reader
			size := int64(-1)
			if file == "-" {
				if name == "" {
					return fmt.Errorf("--name is required when reading stdin")
				}
				r = os.Stdin
			} else {
				f, err := os.Open(file)
				if err != nil {
					return err
				}
				defer f.Close()
				st, err := f.Stat()
				if err != nil {
					return err
				}
				if st.IsDir() {
					return fmt.Errorf("%s is a directory", file)
				}
				r, size = f, st.Size()
				if name == "" {
					name = filepath.Base(file)
				}
			}
			var out json.RawMessage
			path := "/v1/tickets/" + url.PathEscape(id) + "/attachments?name=" + url.QueryEscape(name)
			if err := server().Upload(ctx(), path, r, size, ctype, &out); err != nil {
				return err
			}
			if asJSON {
				return printJSON(out)
			}
			var res engine.AttachResult
			if err := json.Unmarshal(out, &res); err != nil {
				return err
			}
			fmt.Printf("attached %s to %s (attachment %d)\n", name, res.ID, res.Attachment)
			return nil
		}}
	cmd.Flags().StringVar(&name, "name", "", "file name to store (default: the file's base name)")
	cmd.Flags().StringVar(&ctype, "type", "", "content type (default: guessed from the name)")
	return cmd
}

func attachmentGetCmd() *cobra.Command {
	var outPath string
	cmd := &cobra.Command{Use: "get [id] <attachment>", Short: "Download an attachment to stdout, or to a file with -o (ids: qt attachment ls)",
		Args: cobra.RangeArgs(1, 2), RunE: func(_ *cobra.Command, a []string) error {
			id, att, err := partArgs(a, "attachment")
			if err != nil {
				return err
			}
			return downloadTo("/v1/tickets/"+url.PathEscape(id)+"/attachments/"+strconv.FormatUint(att, 10), outPath, 0o644)
		}}
	cmd.Flags().StringVarP(&outPath, "output", "o", "", "write to this file instead of stdout")
	return cmd
}

// downloadTo writes GET path to stdout, or to outPath (created with mode)
// when it is set.
func downloadTo(path, outPath string, mode os.FileMode) error {
	if outPath == "" {
		return server().Download(ctx(), path, os.Stdout)
	}
	if st, err := os.Stat(outPath); err == nil && !st.Mode().IsRegular() {
		f, err := os.OpenFile(outPath, os.O_WRONLY, 0) // e.g. /dev/null
		if err != nil {
			return err
		}
		defer f.Close()
		return server().Download(ctx(), path, f)
	}
	// Download beside the target and rename on success, so a failed
	// download never truncates or removes an existing file.
	f, err := os.CreateTemp(filepath.Dir(outPath), "."+filepath.Base(outPath)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = server().Download(ctx(), path, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), outPath)
}

func attachmentLsCmd() *cobra.Command {
	return &cobra.Command{Use: "ls [id]", Short: "List a ticket's attachments (default ticket: the one the branch is named after)",
		Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, a []string) error {
			id, err := ticketArg(a)
			if err != nil {
				return err
			}
			return call(server(), "GET", "/v1/tickets/"+url.PathEscape(id)+"?fields=attachments", nil, as(func(w io.Writer, t *engine.View) {
				for _, at := range t.Attachments {
					fmt.Fprintln(w, attachmentLine(at))
				}
			}))
		}}
}

func attachmentRmCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{Use: "rm [id] <attachment>", Short: "Remove an attachment and delete its file (write); cannot be undone",
		Args: cobra.RangeArgs(1, 2), RunE: func(_ *cobra.Command, a []string) error {
			id, n, err := partArgs(a, "attachment")
			if err != nil {
				return err
			}
			if !yes && !confirm(fmt.Sprintf("Remove attachment %d from %s and delete its file? This cannot be undone. [y/N] ", n, id)) {
				return errNotDeleted
			}
			return call(server(), "DELETE", fmt.Sprintf("/v1/tickets/%s/attachments/%d", url.PathEscape(id), n), nil, as(deletedText))
		}}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}
