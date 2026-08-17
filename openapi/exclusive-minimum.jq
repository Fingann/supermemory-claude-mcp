# OpenAPI 3.1 -> 3.0 fixup, stage 2 of the conversion pipeline (see Makefile).
#
# 3.1 (JSON Schema 2020-12) writes `exclusiveMinimum: <number>`; 3.0 writes
# `minimum: <number>, exclusiveMinimum: true`. openapi-down-convert leaves the
# numeric form in place, and kin-openapi (oapi-codegen's loader) then fails to
# unmarshal the spec at all ("cannot unmarshal number into ... exclusiveMinimum
# of type bool"). In the current spec this hits the `limit` property of the
# v3/v4 search request bodies.
walk(
  if type=="object" and (.exclusiveMinimum|type)=="number" then
    .minimum = .exclusiveMinimum | .exclusiveMinimum = true
  else . end
)
