# Names no database and uses no connection: it runs against the mod's, which is a connection
pipeline "query_mod_database" {
    step "query" "rows" {
        sql = "select * from test_one order by id"
    }

    output "rows" {
        value = step.query.rows.rows
    }
}
