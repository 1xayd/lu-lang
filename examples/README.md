# Lu Examples

Small standalone programs demonstrating language features. Run any of them with:

```powershell
.\lucc.exe run examples\strings.lu
```

| File | Demonstrates |
|---|---|
| `larpware.lu` | Closures, loops, string building, helper functions |
| `strings.lu` | String concatenation with an empty string |
| `tables.lu` | Table literal and indexing |
| `table_fields.lu` | Field access and dynamic values in tables |
| `many_args.lu` | Functions with eight parameters |

These are demos, not part of `go test`; the automated tests live in `tests/`.
