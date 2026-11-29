# Substrate's database connection strings for the local cluster, built from
# the Secret substrate-postgres. `make substrate` writes the output as a
# values file.
(.data | map_values(@base64d)) as $passwords
| "@substrate-postgres.aviary-data:5432/substrate?sslmode=disable" as $database
| {substrate: {
    database: {
      owner: ("postgresql://substrate_owner_user:" + $passwords.owner + $database),
      readWrite: ("postgresql://substrate_readwrite_user:" + $passwords.readWrite + $database)
    }
  }}
