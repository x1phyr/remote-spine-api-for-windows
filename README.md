# client

# server

build: `go build -o remote-spine-api-server.exe`


# test

curl -X POST 192.168.1.33:22222/spine-json-2-skel \
-H "Content-Type: application/json" \
-d @spine.json \
-o spine.skel


192.168.10.131



curl -X POST 192.168.1.33/spine-json-2-skel \
-H "Content-Type: application/json" \
-d @spine.json \
-o spine.skel