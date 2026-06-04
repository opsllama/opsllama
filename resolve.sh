sed -i '' -e '/<<<<<<< HEAD/d' -e '/=======/d' -e '/>>>>>>> 6b79aec/d' go.mod
go mod tidy
