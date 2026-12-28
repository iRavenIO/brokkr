# bundle

This Go package names a set of files by one digest, and shows that a folder holds exactly those files. It reads an archive that it does not trust. It never runs a file and never looks up a name.

| Function | What it does |
|---|---|
| `Read(archive, bounds)` | Takes the files out of a tar, or a tar in gzip. Gives the files and their list, or one refusal |
| `ListOf(files)` | Gives the list of files that you already have |
| `Digest(list)` | Gives the digest that names the bundle |
| `Write(files, folder)` | Writes the files into a new folder and checks it |
| `Check(folder, digest)` | Compares every file in the folder with the digest |

## The list and the digest

The list is a text with one line for each file: the SHA-256 of the file in 64 lower-case hex digits, two spaces, the path, a line feed. The lines are sorted by the bytes of the path. The digest is `sha256:` and the SHA-256 of that text in hex. The order in the archive, times and owners do not change it.

`sha256sum -c` reads the same list, but **it is not the check**: it does not notice a file that was added. Use `Check`, which fails when a file is changed, missing or added.

`Check` does not look at two things, because the digest does not hold them: empty folders, and the right to run of a file. It has no bound on size: it reads every file in the folder to its end. It speaks for the moment in which it runs. Who can write to the folder afterwards can change it.

## The rules

A `Refusal` has the path and one of these names.

| Rule | Refused |
|---|---|
| `path_too_long` | A path of more than 255 bytes |
| `path_not_utf8` | A path that is not valid UTF-8 |
| `path_control` | A control character: U+0000 to U+001F, U+007F to U+009F, U+2028, U+2029 |
| `path_backslash` | A backslash |
| `path_absolute` | A path that begins with `/`, or with a letter and a colon as on Windows |
| `path_part` | A part that is empty, `.` or `..` |
| `path_not_portable` | A part that not every usual file system can hold: it ends in a dot or a space, holds one of `<>:"\|?*`, is a device name of Windows (`CON`, `PRN`, `AUX`, `NUL`, `CONIN$`, `CONOUT$`, `COM1` to `COM9`, `LPT1` to `LPT9`, and these with `¹`, `²`, `³`), also before an extension, or has at most eight characters that end in `~` and digits, also before an extension |
| `path_not_nfc` | A path that is not in the Unicode form NFC |
| `paths_equal` | Two paths, or two folders above them, that are the same or become the same after NFKC and full case folding (the compatibility caseless match of the Unicode Standard, D146) |
| `path_is_folder` | A file whose path is also a folder of another file |
| `not_plain_file` | A link of any kind, a device, a pipe, a socket, a file with holes, or a global header as `git archive` writes it |
| `runs_no_script` | A file with the right to run that does not begin with `#!` |
| `too_many_files`, `too_many_bytes` | More than the bounds that the caller gave |
| `empty` | No file at all |
| `archive_broken` | An archive that cannot be read, that was cut, or that has something behind its end |
| `digest_differs` | `Check` only: the files are not those of the digest |

The rules on one path are tried in the order of the table. The sizes are counted while the archive is read and after it is unpacked. The headers of the archive have a bound too, so an archive without files cannot go on for ever.

A tar made with `tar -cf - .` has paths that begin with `./` and is refused. Name the files instead.

A file is written with the right to run exactly when its first two bytes are `#!`.

## The test cases

`testdata/` serves a library in any language. `cases.json` names each archive with its bounds and the digest or the refusal that must come out, and each folder with the digest to check it against. In the path of a refusal, each run of bytes that are not UTF-8 stands as one U+FFFD. Of a longer path only the first 255 bytes are kept, or up to three less so that no character is cut.

After a change of the archives in `fixtures_test.go`, write them again with `go test ./bundle -update`.

The tables in `unicode_tables.go` are of Unicode 17.0.0. They come from the Unicode Character Database, © Unicode, Inc., under the [Unicode License](https://www.unicode.org/license.txt). `go generate ./bundle` writes them.
