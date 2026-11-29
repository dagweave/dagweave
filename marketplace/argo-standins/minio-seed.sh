#!/bin/sh
set -eu
export AWS_ACCESS_KEY_ID=ciuser AWS_SECRET_ACCESS_KEY=cicicici AWS_DEFAULT_REGION=us-east-1 AWS_ENDPOINT_URL=http://127.0.0.1:9000
until aws s3 mb s3://logs >/dev/null 2>&1; do sleep 1; done
aws s3 mb s3://backups >/dev/null
aws s3 mb s3://library >/dev/null
put() { printf '%s' "$2" | aws s3 cp - "s3://$1" --only-show-errors; }
put "logs/app/old one.log" x
put "logs/app/old  two spaces.log" x
put "logs/app/sub/nested.log" x
put "logs/other/keep.log" x
put "library/incoming/a.txt" "first
"
put "library/incoming/b.txt" "second file
"
put "library/data/orders.csv" "id,status,amount
1,new,10
2,paid,20
3,shipped,30
"
touch /tmp/seeded
exec sleep 86400
