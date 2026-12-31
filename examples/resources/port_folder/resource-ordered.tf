resource "port_folder" "example" {
  identifier = "example-folder"
  title      = "Example folder"
  icon       = "Folder"
  after      = "example-first"
}
